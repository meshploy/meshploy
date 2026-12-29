package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/meshploy/packages/client"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var (
	applyFile     string
	applyProject  string
	applyName     string
	applyEnvFile  string
	applyNoDeploy bool
)

var applyCmd = &cobra.Command{
	Use:   "apply",
	Short: "Deploy an app from a compose manifest (upsert a stack and reconcile it)",
	Long: `Apply a Docker Compose–style manifest (with x-meshploy extensions) to a project.

The manifest is upserted as a stack named --name (default: the manifest file's
base name) and reconciled into live services in a single call. Idempotent — run
it again to converge on the same spec.

Services the apply changes are rolled out, so a changed image or command reaches
the cluster. A stopped service is never started, and --no-deploy writes the
records without rolling anything out.

A manifest that interpolates ${NAME} values takes them from --env-file; they
are stored on the stack, so a later apply without the flag keeps them.

Example:
  meshploy apply -f compose.yml --project my-project`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if applyFile == "" {
			return fmt.Errorf("-f/--file is required")
		}
		data, err := os.ReadFile(applyFile)
		if err != nil {
			return fmt.Errorf("read manifest: %w", err)
		}

		name := applyName
		if name == "" {
			base := filepath.Base(applyFile)
			name = strings.TrimSuffix(base, filepath.Ext(base))
		}

		files, err := manifestFiles(applyFile, data)
		if err != nil {
			return err
		}

		manifest := client.ManifestBody{Name: name, Spec: string(data), Files: files}
		if applyEnvFile != "" {
			// The values the manifest interpolates as ${NAME}. They are the
			// stack's, not this machine's, so they are sent with it.
			env, err := os.ReadFile(applyEnvFile)
			if err != nil {
				return fmt.Errorf("read env file: %w", err)
			}
			manifest.Variables, err = client.ParseKeyValues(string(env))
			if err != nil {
				return fmt.Errorf("%s: %w", applyEnvFile, err)
			}
		}

		c := apiClient()
		pid := resolveProjectID(applyProject)
		result, err := c.ApplyManifest(orgID(), pid, manifest, client.ApplyOptions{NoDeploy: applyNoDeploy})
		if err != nil {
			return err
		}

		fmt.Printf("Stack %q applied.\n", name)
		printApplyResult(result)
		return nil
	},
}

// manifestFiles reads what a manifest's configs: and secrets: name by file:, and
// its services by env_file:, relative to the manifest, so they reach the server with it: the server has
// no access to this machine. A file that is missing stops the apply, as it
// stops docker compose.
func manifestFiles(manifestPath string, data []byte) (map[string]string, error) {
	type fileRef struct {
		File string `yaml:"file"`
	}
	var doc struct {
		Configs map[string]fileRef `yaml:"configs"`
		Secrets map[string]fileRef `yaml:"secrets"`
		// Services by name; env_file is a path, or a list of paths or of
		// path/required.
		Services map[string]struct {
			EnvFile any `yaml:"env_file"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil // the server reports a manifest it cannot read
	}
	var paths []string
	for _, refs := range []map[string]fileRef{doc.Configs, doc.Secrets} {
		for _, r := range refs {
			if r.File != "" {
				paths = append(paths, r.File)
			}
		}
	}
	// One that may be missing: marked so, or the .env the stack's variables
	// stand for on the server.
	optional := map[string]bool{}
	addEnv := func(p string, required bool) {
		if p == "" {
			return
		}
		paths = append(paths, p)
		if !required || filepath.Clean(p) == ".env" {
			optional[p] = true
		}
	}
	for _, svc := range doc.Services {
		entries, ok := svc.EnvFile.([]any)
		if !ok {
			entries = []any{svc.EnvFile}
		}
		for _, e := range entries {
			switch v := e.(type) {
			case string:
				addEnv(v, true)
			case map[string]any:
				p, _ := v["path"].(string)
				required, set := v["required"].(bool)
				addEnv(p, required || !set)
			}
		}
	}
	files := map[string]string{}
	total := 0
	for _, p := range paths {
		if _, done := files[p]; done {
			continue
		}
		full := p
		if !filepath.IsAbs(p) {
			full = filepath.Join(filepath.Dir(manifestPath), p)
		}
		b, err := os.ReadFile(full)
		if errors.Is(err, os.ErrNotExist) && optional[p] {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		if len(b) > 1<<20 {
			return nil, fmt.Errorf("%s is larger than 1 MiB, the most a config file can hold", p)
		}
		if total += len(b); total > 6<<20 {
			return nil, fmt.Errorf("the manifest's files come to more than 6 MiB")
		}
		files[p] = string(b)
	}
	return files, nil
}

func printApplyResult(r *client.ApplyResult) {
	if len(r.Created) > 0 {
		fmt.Printf("  Created: %s\n", strings.Join(r.Created, ", "))
	}
	if len(r.Updated) > 0 {
		fmt.Printf("  Updated: %s\n", strings.Join(r.Updated, ", "))
	}
	if len(r.Deployed) > 0 {
		fmt.Printf("  Rolled out: %s\n", strings.Join(r.Deployed, ", "))
	}
	if len(r.Deleted) > 0 {
		fmt.Printf("  Deleted: %s\n", strings.Join(r.Deleted, ", "))
	}
	if len(r.Warnings) > 0 {
		fmt.Println("  Warnings:")
		for _, w := range r.Warnings {
			fmt.Printf("    - %s\n", w)
		}
	}
	if len(r.Errors) > 0 {
		fmt.Println("  Errors:")
		for _, e := range r.Errors {
			fmt.Printf("    - %s\n", e)
		}
	}
}

func init() {
	applyCmd.Flags().StringVarP(&applyFile, "file", "f", "", "Path to the compose manifest (required)")
	applyCmd.Flags().StringVar(&applyProject, "project", "", "Project or level, by ID or slug")
	applyCmd.Flags().StringVar(&applyName, "name", "", "Stack name (default: manifest file base name)")
	applyCmd.Flags().StringVar(&applyEnvFile, "env-file", "", "File of KEY=VALUE lines the manifest interpolates as ${KEY}")
	applyCmd.Flags().BoolVar(&applyNoDeploy, "no-deploy", false, "Update the records without rolling anything out")
	rootCmd.AddCommand(applyCmd)
}
