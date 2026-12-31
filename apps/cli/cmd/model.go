package cmd

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/meshploy/packages/client"
	"github.com/spf13/cobra"
)

var modelProject string

var modelCmd = &cobra.Command{
	Use:   "model",
	Short: "Manage the model files your apps use",
}

// modelSize writes a size the way people read one.
func modelSize(n int64) string {
	switch {
	case n == 0:
		return "-"
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	}
	return fmt.Sprintf("%d KB", max(n>>10, 1))
}

// modelWhere is the machines that have a model, and how far the others are.
func modelWhere(m client.Model) string {
	var at []string
	for _, c := range m.Copies {
		switch {
		case c.Outdated:
		case c.Status == "ready":
			at = append(at, c.NodeName)
		case c.Status == "downloading" && c.BytesTotal > 0:
			at = append(at, fmt.Sprintf("%s (%d%%)", c.NodeName, c.BytesDone*100/c.BytesTotal))
		default:
			at = append(at, c.NodeName+" ("+c.Status+")")
		}
	}
	if len(at) == 0 {
		return "-"
	}
	return strings.Join(at, ", ")
}

var modelListCmd = &cobra.Command{
	Use:   "list",
	Short: "List a project's models",
	RunE: func(cmd *cobra.Command, args []string) error {
		models, err := apiClient().ListModels(orgID(), resolveProjectID(modelProject))
		if err != nil {
			return err
		}
		if len(models) == 0 {
			fmt.Println("No models found.")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tFROM\tFILES\tSIZE\tON\tUSED BY")
		for _, m := range models {
			from := "addresses"
			if m.Repo != "" {
				from = m.Repo + "@" + m.Revision[:min(8, len(m.Revision))]
			}
			users := make([]string, len(m.Services))
			for i, s := range m.Services {
				users[i] = s.ServiceName
			}
			fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\n", m.Name, from, len(m.Files), modelSize(m.SizeBytes), modelWhere(m), strings.Join(users, ", "))
		}
		return w.Flush()
	},
}

var modelFilesCmd = &cobra.Command{
	Use:   "files <repository>",
	Short: "List the files of a Hugging Face repository",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		revision, _ := cmd.Flags().GetString("revision")
		pid := resolveProjectID(modelProject)
		credential, err := savedToken(cmd, pid)
		if err != nil {
			return err
		}
		rev, err := apiClient().LookupModel(orgID(), pid, args[0], revision, credential)
		if err != nil {
			return err
		}
		license := rev.License
		if license == "" {
			license = "not stated"
		}
		fmt.Printf("%s at %s, license: %s\n\n", rev.Repo, rev.Revision, license)
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		for _, f := range rev.Files {
			fmt.Fprintf(w, "%s\t%s\n", f.Path, modelSize(f.Size))
		}
		return w.Flush()
	},
}

// modelFiles reads --file values: a path in a repository, or path=address.
func modelFiles(values []string, repo string) ([]client.ModelFileBody, error) {
	var files []client.ModelFileBody
	for _, v := range values {
		if repo != "" {
			files = append(files, client.ModelFileBody{Path: v})
			continue
		}
		path, address, ok := strings.Cut(v, "=")
		if !ok {
			return nil, fmt.Errorf("--file %q: without --repo, write path=https://address", v)
		}
		address, sum, _ := strings.Cut(address, "#sha256:")
		files = append(files, client.ModelFileBody{Path: path, URL: address, SHA256: sum})
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("name at least one --file (list a repository's with: meshploy model files <repository>)")
	}
	return files, nil
}

var modelAddCmd = &cobra.Command{
	Use:   "add <name>",
	Short: "Add a model from a Hugging Face repository or from https addresses",
	Example: `  meshploy model add auraface --repo fal/AuraFace-v1 --file glintr100.onnx
  meshploy model add detector --file 'detector.onnx=https://example.com/detector.onnx#sha256:8f23...'`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		repo, _ := cmd.Flags().GetString("repo")
		revision, _ := cmd.Flags().GetString("revision")
		size, _ := cmd.Flags().GetInt("size")
		named, _ := cmd.Flags().GetStringArray("file")
		files, err := modelFiles(named, repo)
		if err != nil {
			return err
		}
		body := client.CreateModelBody{Name: args[0], Source: "url", Repo: repo, Revision: revision, StorageGB: size, Files: files}
		if repo != "" {
			body.Source = "huggingface"
		}
		pid := resolveProjectID(modelProject)
		if body.CredentialID, err = savedToken(cmd, pid); err != nil {
			return err
		}
		m, err := apiClient().CreateModel(orgID(), pid, body)
		if err != nil {
			return err
		}
		fmt.Printf("✔  Model %q added, %d file(s), %s.\n", m.Name, len(m.Files), modelSize(m.SizeBytes))
		if m.Repo != "" {
			license := m.License
			if license == "" {
				license = "not stated"
			}
			fmt.Printf("   Kept at commit %s. License: %s.\n", m.Revision, license)
		}
		fmt.Printf("   Use it with: meshploy model attach %s --service <name>\n", m.Name)
		return nil
	},
}

// modelAndService finds what attach and detach name.
func modelAndService(cmd *cobra.Command, name string) (c *client.Client, pid string, m *client.Model, svc *client.Service, err error) {
	c, pid = apiClient(), resolveProjectID(modelProject)
	ref, _ := cmd.Flags().GetString("service")
	if m, err = c.GetModelByName(orgID(), pid, name); err != nil {
		return
	}
	svc, err = c.GetServiceByName(orgID(), pid, ref)
	return
}

var modelAttachCmd = &cobra.Command{
	Use:   "attach <model> --service <name|id>",
	Short: "Mount a model in an app, from its next deploy",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, pid, m, svc, err := modelAndService(cmd, args[0])
		if err != nil {
			return err
		}
		mount, _ := cmd.Flags().GetString("mount")
		at, err := c.AttachModel(orgID(), pid, svc.ID, m.ID, mount)
		if err != nil {
			return err
		}
		fmt.Printf("✔  Model %q attached to %q at %s. Deploy it to have the files there.\n", m.Name, svc.Name, at)
		return nil
	},
}

var modelDetachCmd = &cobra.Command{
	Use:   "detach <model> --service <name|id>",
	Short: "Take a model out of an app, from its next deploy",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, pid, m, svc, err := modelAndService(cmd, args[0])
		if err != nil {
			return err
		}
		if err := c.DetachModel(orgID(), pid, svc.ID, m.ID); err != nil {
			return err
		}
		fmt.Printf("✔  Model %q detached. %q keeps it until its next deploy.\n", m.Name, svc.Name)
		return nil
	},
}

var modelDownloadCmd = &cobra.Command{
	Use:   "download <model>",
	Short: "Download a model to a machine ahead of a deploy",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, pid := apiClient(), resolveProjectID(modelProject)
		m, err := c.GetModelByName(orgID(), pid, args[0])
		if err != nil {
			return err
		}
		node, _ := cmd.Flags().GetString("node")
		at, err := c.DownloadModel(orgID(), pid, m.ID, node)
		if err != nil {
			return err
		}
		if at.Status == "ready" {
			fmt.Printf("✔  %s already has %q.\n", at.NodeName, m.Name)
			return nil
		}
		fmt.Printf("Downloading %q to %s. See how far it is with: meshploy model list\n", m.Name, at.NodeName)
		return nil
	},
}

var modelRemoveCmd = &cobra.Command{
	Use:     "rm <model>",
	Aliases: []string{"delete"},
	Short:   "Delete a model no app uses, with its files on every machine",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, pid := apiClient(), resolveProjectID(modelProject)
		m, err := c.GetModelByName(orgID(), pid, args[0])
		if err != nil {
			return err
		}
		if yes, _ := cmd.Flags().GetBool("yes"); !yes {
			fmt.Printf("Delete model %q and its files on every machine? [y/N]: ", m.Name)
			var answer string
			fmt.Scanln(&answer)
			if answer != "y" && answer != "Y" {
				fmt.Println("Aborted.")
				return nil
			}
		}
		if err := c.DeleteModel(orgID(), pid, m.ID); err != nil {
			return err
		}
		fmt.Printf("✔  Model %q deleted.\n", m.Name)
		return nil
	},
}

func init() {
	modelCmd.PersistentFlags().StringVarP(&modelProject, "project", "p", "", "Project or level, by ID or slug")
	modelRemoveCmd.Flags().BoolP("yes", "y", false, "Skip confirmation")
	modelFilesCmd.Flags().String("revision", "", "Branch, tag or commit (default main)")
	modelAddCmd.Flags().String("repo", "", "Hugging Face repository, e.g. fal/AuraFace-v1")
	modelAddCmd.Flags().String("revision", "", "Branch, tag or commit (default main)")
	modelAddCmd.Flags().StringArray("file", nil, "A file in the repository, or path=https://address[#sha256:<checksum>]; repeat for more")
	modelAddCmd.Flags().Int("size", 0, "The most the files may take, in GB")
	for _, c := range []*cobra.Command{modelFilesCmd, modelAddCmd} {
		c.Flags().String("use-token", "", "Name of a saved token, for a gated or private repository (see: meshploy model token)")
	}
	for _, c := range []*cobra.Command{modelAttachCmd, modelDetachCmd} {
		c.Flags().String("service", "", "Service name or ID (required)")
		_ = c.MarkFlagRequired("service")
	}
	modelAttachCmd.Flags().String("mount", "", "Folder in the container (default /models/<name>)")
	modelDownloadCmd.Flags().String("node", "", "Node ID (default the machine with the most memory free)")
	modelCmd.AddCommand(modelListCmd, modelFilesCmd, modelAddCmd, modelAttachCmd, modelDetachCmd, modelDownloadCmd, modelRemoveCmd, modelTokenCmd)
	rootCmd.AddCommand(modelCmd)
}
