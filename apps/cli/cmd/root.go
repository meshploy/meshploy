package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/meshploy/apps/cli/internal/config"
	"github.com/meshploy/packages/client"
	"github.com/spf13/cobra"
)

// resolveProject returns the project ID from the --project flag, the local
// .meshploy file, or exits with a helpful error.
func resolveProject(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	link, err := config.LoadProjectLink()
	if err == nil && link != nil && link.ProjectID != "" {
		return link.ProjectID
	}
	fmt.Fprintln(os.Stderr, "error: no project specified. Use --project <id|slug> or run: meshploy link <project>")
	os.Exit(1)
	return ""
}

var (
	cfgAPIURL string // --api-url flag override
	loadedCfg *config.Config
)

var rootCmd = &cobra.Command{
	Use:   "meshploy",
	Short: "Meshploy CLI — manage your infrastructure from the terminal",
	Long: `meshploy is the command-line interface for Meshploy.

Authenticate once with:
  meshploy auth login

Or, in CI, without logging in, set:
  MESHPLOY_URL    the server, https://api.<your domain>
  MESHPLOY_TOKEN  an agent's key
  MESHPLOY_ORG    the organisation's slug, for a CLI token with several

Then manage nodes, clusters, and more.`,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func init() {
	cobra.OnInitialize(initConfig)
	rootCmd.PersistentFlags().StringVar(&cfgAPIURL, "api-url", "", "Meshploy API base URL; one that is not the saved login's needs MESHPLOY_TOKEN")
}

func initConfig() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not load config: %v\n", err)
		cfg = &config.Config{}
	}
	loadedCfg = cfg
	tok, given := envToken()
	if given {
		loadedCfg = &config.Config{APIURL: cfg.APIURL, Token: tok}
	}
	if u := strings.TrimRight(cmp.Or(cfgAPIURL, os.Getenv("MESHPLOY_URL")), "/"); u != "" && u != cfg.APIURL {
		// The saved login is for its own server alone.
		if !given {
			loadedCfg = &config.Config{}
		}
		loadedCfg.APIURL = u
	}
	if os.Getenv("MESHPLOY_ORG") != "" {
		loadedCfg.OrgID = "" // resolveOrg finds the one named
	}
}

// envToken is CI's way in: MESHPLOY_TOKEN, an agent's key above all. One set
// but empty is a missing secret, never a reason to act as the saved login. A
// node's install leaves its own token (mreg-, mprov-) under the same name.
func envToken() (tok string, given bool) {
	tok, given = os.LookupEnv("MESHPLOY_TOKEN")
	tok = strings.TrimSpace(tok) // a secret read from a file ends its line
	return tok, given && !strings.HasPrefix(tok, "mreg-") && !strings.HasPrefix(tok, "mprov-")
}

// checkLogin is why commands cannot reach the API, or nil.
func checkLogin() error {
	if loadedCfg.APIURL == "" || loadedCfg.Token == "" {
		tok, given := envToken()
		if given && tok == "" {
			return errors.New("not logged in: MESHPLOY_TOKEN is set but empty")
		}
		if saved, err := config.Load(); err == nil && saved.Token != "" && loadedCfg.APIURL != "" && loadedCfg.APIURL != saved.APIURL {
			return fmt.Errorf("the saved login is for %s, and --api-url or MESHPLOY_URL names %s: leave it out, or set MESHPLOY_TOKEN too", saved.APIURL, loadedCfg.APIURL)
		}
		if !given && tok != "" {
			return errors.New("not logged in: MESHPLOY_TOKEN holds a node's token, not an agent's key")
		}
		return errors.New("not logged in. Run: meshploy auth login, or set MESHPLOY_URL and MESHPLOY_TOKEN")
	}
	if !strings.Contains(loadedCfg.APIURL, "://") {
		return fmt.Errorf("%q is not a full address: set MESHPLOY_URL (or --api-url) to one like https://api.example.com", loadedCfg.APIURL)
	}
	return nil
}

// apiClient returns an authenticated client or exits with an error.
func apiClient() *client.Client {
	if err := checkLogin(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	return client.New(loadedCfg.APIURL, loadedCfg.Token)
}

// orgID returns the organisation commands act on, or exits with a helpful error.
func orgID() string {
	org, err := resolveOrg()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	return org
}

// resolveOrg is the organisation named by MESHPLOY_ORG (its id or slug), else
// the saved one, else the only one the login belongs to. A token from the
// environment names none, so one in several organisations must be told which.
func resolveOrg() (string, error) {
	if loadedCfg.OrgID != "" {
		return loadedCfg.OrgID, nil
	}
	if err := checkLogin(); err != nil {
		return "", err
	}
	orgs, err := apiClient().ListOrgs()
	if err != nil {
		return "", err
	}
	org, err := pickOrg(orgs, os.Getenv("MESHPLOY_ORG"))
	loadedCfg.OrgID = org.ID // asked for once a command
	return org.ID, err
}

// pickOrg is the organisation want names by id or slug, or with want empty
// the only one.
func pickOrg(orgs []client.Org, want string) (client.Org, error) {
	slugs := make([]string, len(orgs))
	for i, o := range orgs {
		if want != "" && (o.ID == want || o.Slug == want) {
			return o, nil
		}
		slugs[i] = o.Slug
	}
	switch {
	case want != "":
		return client.Org{}, fmt.Errorf("%s is none of this login's organisations (%s)", want, strings.Join(slugs, ", "))
	case len(orgs) == 1:
		return orgs[0], nil
	case len(orgs) == 0:
		return client.Org{}, errors.New("this login belongs to no organisation")
	}
	return client.Org{}, fmt.Errorf("this login belongs to several organisations: set MESHPLOY_ORG to one of %s", strings.Join(slugs, ", "))
}
