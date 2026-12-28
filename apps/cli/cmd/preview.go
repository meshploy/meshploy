package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/meshploy/packages/client"
	"github.com/spf13/cobra"
)

var previewCmd = &cobra.Command{
	Use:   "preview",
	Short: "Preview a project's pull requests",
	Long: `A preview runs an open pull request in a temporary copy of the project, at an
address of its own. An owner or admin first turns previews on for the workspace,
on the console's Features page.

A running preview is a project to every other command, by its slug:
  meshploy service logs web --project shop-pr-12`,
}

var previewProject string

// previewTarget is the project whose previews are meant, given by itself or by
// any of its levels.
func previewTarget() (*client.Client, string, *client.Project, error) {
	ref := resolveProject(previewProject)
	c, org := apiClient(), orgID()
	p, err := c.GetProjectOf(org, ref)
	return c, org, p, err
}

var previewListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the open pull requests and their previews",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, org, p, err := previewTarget()
		if err != nil {
			return err
		}
		state, err := c.GetPreviewSettings(org, p.ID)
		if err != nil {
			return err
		}
		if !state.Enabled || state.Settings == nil {
			fmt.Printf("Previews are off for %s. Turn them on with: meshploy preview on\n", p.Name)
			return nil
		}
		previews, err := c.ListPreviews(org, p.ID)
		if err != nil {
			return err
		}
		return writePreviews(os.Stdout, p, state, previews)
	},
}

func writePreviews(out io.Writer, p *client.Project, state *client.ProjectPreviews, previews []client.Preview) error {
	set := state.Settings
	if len(previews) == 0 {
		// After a check that failed, none here says nothing of how many there are.
		switch {
		case set.LastError != "":
			fmt.Fprintln(out, "No previews.")
		case set.CheckedAt == nil:
			fmt.Fprintln(out, "The pull requests have not been checked yet.")
		default:
			fmt.Fprintln(out, "No open pull requests to preview.")
		}
	} else {
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "PULL REQUEST\tTITLE\tSTATUS\tPROJECT\tADDRESS")
		for _, v := range previews {
			slug, address := "-", "-"
			if v.LevelID != "" {
				slug = p.Slug + "-" + v.LevelName
			}
			if len(v.Hostnames) > 0 {
				address = "https://" + strings.Join(v.Hostnames, " https://")
			}
			fmt.Fprintf(w, "%s#%d\t%s\t%s\t%s\t%s\n", v.Repo, v.Number, oneLine(v.Title, 50), previewStatus(v), slug, address)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		for _, v := range previews {
			if v.Error != "" {
				fmt.Fprintf(out, "\n%s#%d: %s\n", v.Repo, v.Number, v.Error)
			}
		}
	}
	if set.LastError != "" {
		fmt.Fprintf(out, "\nThe last check of the pull requests failed: %s\n", set.LastError)
	}
	if set.CommentsRefused != "" && !set.CommentsOff {
		fmt.Fprintf(out, "\n%s is not allowed to comment on the pull requests. The project's settings in the console say what it needs.\n", oneLine(set.CommentsRefused, 80))
	}
	warnProductionServices(out, state.ProductionServices)
	return nil
}

// warnProductionServices says which of production's services previews call.
func warnProductionServices(out io.Writer, names []string) {
	if len(names) > 0 {
		fmt.Fprintf(out, "\nPreviews call these services in production, which use its real data: %s\n", strings.Join(names, ", "))
	}
}

// oneLine is text someone else wrote, such as a pull request's title, made safe
// to print in a row: no control characters, which a terminal would act on, and
// no longer than max.
func oneLine(s string, max int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r < ' ' || (r >= 0x7f && r < 0xa0) }), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-3]) + "..."
	}
	return s
}

// previewStatus says where a preview stands; a running one is as well as the
// worst of its services.
func previewStatus(v client.Preview) string {
	switch v.Status {
	case "waiting":
		return "waiting for another to close"
	case "idle":
		return "stopped, the next push starts it"
	case "removed":
		return "deleted, the next push starts it"
	case "live":
	default:
		return v.Status
	}
	deploying := false
	for _, s := range v.Services {
		switch s.Status {
		case "error", "failed":
			return s.Name + " failed"
		case "deploying":
			deploying = true
		}
	}
	if deploying {
		return "deploying"
	}
	return "live"
}

var previewOnCmd = &cobra.Command{
	Use:   "on",
	Short: "Turn previews on for a project, or change their settings",
	Long: `Turns previews on, copying the project's lowest level unless --level names another.
Run again with a flag to change that setting; the others stay as they are.`,
	Example: `  meshploy preview on --project shop
  meshploy preview on --project shop --level staging --max 3
  meshploy preview on --project shop --comments=false`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, org, p, err := previewTarget()
		if err != nil {
			return err
		}
		levels, err := c.ListEnvironments(org, p.ID)
		if err != nil {
			return err
		}
		state, err := c.GetPreviewSettings(org, p.ID)
		if err != nil {
			return err
		}
		body, err := previewSettings(cmd, state.Settings, levels)
		if err != nil {
			return err
		}
		before := state.Settings
		var ask string
		switch {
		case body.UseProductionDatabase && (before == nil || !before.UseProductionDatabase):
			ask = "Let unmerged code read and write production's databases"
			if before != nil {
				ask += ", and make every preview again"
			}
		case before != nil && (before.BaseLevelID != body.BaseLevelID || before.UseProductionDatabase != body.UseProductionDatabase):
			ask = "This deletes every running preview with its data, and makes them again. Go on"
		}
		if ask != "" && !confirmed(cmd, ask) {
			return errors.New("nothing changed")
		}
		after, err := c.SetPreviewSettings(org, p.ID, body)
		if err != nil {
			return err
		}
		if before != nil {
			fmt.Printf("✔  Preview settings of %s saved.\n", p.Name)
			warnProductionServices(os.Stdout, after.ProductionServices)
			return nil
		}
		fmt.Printf("✔  Previews are on for %s.\n", p.Name)
		if len(after.Repos) == 0 {
			fmt.Println("No service here is built through a GitHub, GitLab or Gitea connection, so there are no pull requests to read yet.")
		} else {
			fmt.Printf("Reading the pull requests of %s. See them with: meshploy preview list\n", strings.Join(after.Repos, ", "))
		}
		warnProductionServices(os.Stdout, after.ProductionServices)
		return nil
	},
}

// previewSettings is what to save: the settings there are, or the defaults,
// with the flags given on top. Every setting is sent, since one left out would
// go back to its default.
func previewSettings(cmd *cobra.Command, now *client.PreviewSettings, levels []client.EnvironmentLevel) (client.SetPreviewSettingsBody, error) {
	var body client.SetPreviewSettingsBody
	if len(levels) == 0 {
		return body, errors.New("this project has no level you may open")
	}
	if now != nil {
		body = client.SetPreviewSettingsBody{BaseLevelID: now.BaseLevelID, MaxActive: now.MaxActive, IdleDays: now.IdleDays,
			UseProductionDatabase: now.UseProductionDatabase, CommentsOff: now.CommentsOff}
	} else {
		body.BaseLevelID = levels[len(levels)-1].ProjectID // production comes first
	}
	f := cmd.Flags()
	if f.Changed("level") {
		want, _ := f.GetString("level")
		var names []string
		body.BaseLevelID = ""
		for _, l := range levels {
			if want == l.Name || want == l.Namespace || want == l.ProjectID {
				body.BaseLevelID = l.ProjectID
			}
			names = append(names, l.Name)
		}
		if body.BaseLevelID == "" {
			return body, fmt.Errorf("no level %q; there are: %s", want, strings.Join(names, ", "))
		}
	}
	for _, n := range []struct {
		flag string
		most int
		to   *int
	}{{"max", 20, &body.MaxActive}, {"idle-days", 30, &body.IdleDays}} {
		if !f.Changed(n.flag) {
			continue
		}
		v, _ := f.GetInt(n.flag)
		if v < 1 || v > n.most {
			return body, fmt.Errorf("--%s must be from 1 to %d", n.flag, n.most)
		}
		*n.to = v
	}
	if f.Changed("comments") {
		on, _ := f.GetBool("comments")
		body.CommentsOff = !on
	}
	if f.Changed("production-databases") {
		body.UseProductionDatabase, _ = f.GetBool("production-databases")
	}
	return body, nil
}

// confirmed asks a yes or no question, unless --yes answered it.
func confirmed(cmd *cobra.Command, question string) bool {
	if yes, _ := cmd.Flags().GetBool("yes"); yes {
		return true
	}
	fmt.Printf("%s? [y/N]: ", question)
	var answer string
	fmt.Scanln(&answer)
	return answer == "y" || answer == "Y"
}

var previewOffCmd = &cobra.Command{
	Use:   "off",
	Short: "Turn previews off for a project and delete the ones there are",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, org, p, err := previewTarget()
		if err != nil {
			return err
		}
		if !confirmed(cmd, fmt.Sprintf("Turn previews off for %s and delete every one, with its data", p.Name)) {
			return errors.New("nothing changed")
		}
		if err := c.DisablePreviews(org, p.ID); err != nil {
			return err
		}
		fmt.Printf("✔  Previews are off for %s.\n", p.Name)
		return nil
	},
}

var previewCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Look at the open pull requests now, rather than in a few minutes",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, org, p, err := previewTarget()
		if err != nil {
			return err
		}
		if err := c.SyncPreviews(org, p.ID); err != nil {
			return err
		}
		fmt.Println("Checking the pull requests. See them with: meshploy preview list")
		return nil
	},
}

var previewDeleteCmd = &cobra.Command{
	Use:   "delete <number>",
	Short: "Delete a pull request's preview, until its next push",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, org, p, err := previewTarget()
		if err != nil {
			return err
		}
		previews, err := c.ListPreviews(org, p.ID)
		if err != nil {
			return err
		}
		repo, _ := cmd.Flags().GetString("repo")
		v, err := findPreview(previews, args[0], repo)
		if err != nil {
			return err
		}
		if !confirmed(cmd, fmt.Sprintf("Delete the preview of %s#%d, with its data", v.Repo, v.Number)) {
			return errors.New("nothing changed")
		}
		if err := c.DeletePreview(org, p.ID, v.ID); err != nil {
			return err
		}
		fmt.Printf("✔  Preview of %s#%d deleted. The next push makes it again.\n", v.Repo, v.Number)
		return nil
	},
}

// findPreview picks a pull request by number, and by repository where two of
// them have one of that number.
func findPreview(previews []client.Preview, ref, repo string) (*client.Preview, error) {
	number, err := strconv.Atoi(strings.TrimPrefix(ref, "#"))
	if err != nil {
		return nil, fmt.Errorf("%q is not a pull request's number", ref)
	}
	var found *client.Preview
	for i, v := range previews {
		if v.Number != number || (repo != "" && !strings.EqualFold(repo, v.Repo)) {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("both %s and %s have a pull request %d: name one with --repo", found.Repo, v.Repo, number)
		}
		found = &previews[i]
	}
	if found == nil {
		return nil, fmt.Errorf("no preview of a pull request %d here", number)
	}
	return found, nil
}

func init() {
	previewCmd.PersistentFlags().StringVarP(&previewProject, "project", "p", "", "Project ID or slug (overrides .meshploy)")
	previewOnFlags(previewOnCmd)
	previewOffCmd.Flags().BoolP("yes", "y", false, "Skip confirmation")
	previewDeleteCmd.Flags().BoolP("yes", "y", false, "Skip confirmation")
	previewDeleteCmd.Flags().String("repo", "", "The pull request's repository, when two have one of that number")
	previewCmd.AddCommand(previewListCmd, previewOnCmd, previewOffCmd, previewCheckCmd, previewDeleteCmd)
	rootCmd.AddCommand(previewCmd)
}

func previewOnFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.String("level", "", "The level previews copy, such as staging (default the lowest)")
	f.Int("max", 5, "How many run at once, from 1 to 20")
	f.Int("idle-days", 7, "Days without activity before one is deleted, from 1 to 30")
	f.Bool("comments", true, "Keep a comment on each pull request with its preview's address")
	f.Bool("production-databases", false, "Let previews use production's databases instead of empty ones")
	f.BoolP("yes", "y", false, "Skip confirmation")
}
