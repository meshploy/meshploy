package cmd

import (
	"bufio"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// Hugging Face tokens for models. A token is asked for, never taken as an
// argument, which would leave it in the shell's history.

var modelTokenCmd = &cobra.Command{
	Use:   "token",
	Short: "Manage the Hugging Face tokens models are downloaded with",
}

// savedToken is the ID of the token --use-token names, "" for none.
func savedToken(cmd *cobra.Command, projectID string) (string, error) {
	name, _ := cmd.Flags().GetString("use-token")
	if name == "" {
		return "", nil
	}
	t, err := apiClient().GetModelToken(orgID(), projectID, name)
	if err != nil {
		return "", err
	}
	return t.ID, nil
}

var modelTokenListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the tokens a project may use",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		tokens, err := apiClient().ListModelTokens(orgID(), resolveProjectID(modelProject))
		if err != nil {
			return err
		}
		if len(tokens) == 0 {
			fmt.Println("No tokens saved.")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tACCOUNT\tFOR")
		for _, t := range tokens {
			scope := "this project"
			if t.EveryProject {
				scope = "every project"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", t.Name, t.Account, scope)
		}
		return w.Flush()
	},
}

var modelTokenAddCmd = &cobra.Command{
	Use:   "add <name>",
	Short: "Save a Hugging Face token, which is asked for",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		everyProject, _ := cmd.Flags().GetBool("every-project")
		pid := resolveProjectID(modelProject)
		token, err := readSecret(bufio.NewScanner(os.Stdin), "Hugging Face token")
		if err != nil {
			return err
		}
		t, err := apiClient().AddModelToken(orgID(), pid, args[0], token, everyProject)
		if err != nil {
			return err
		}
		fmt.Printf("✔  Token %q saved, of the account %s.\n", t.Name, t.Account)
		return nil
	},
}

var modelTokenReplaceCmd = &cobra.Command{
	Use:   "replace <name>",
	Short: "Replace a saved token, for every model that uses it",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		pid := resolveProjectID(modelProject)
		t, err := apiClient().GetModelToken(orgID(), pid, args[0])
		if err != nil {
			return err
		}
		token, err := readSecret(bufio.NewScanner(os.Stdin), "New Hugging Face token")
		if err != nil {
			return err
		}
		if err := apiClient().ReplaceModelToken(orgID(), pid, t.ID, token); err != nil {
			return err
		}
		fmt.Printf("✔  Token %q replaced.\n", t.Name)
		return nil
	},
}

var modelTokenRemoveCmd = &cobra.Command{
	Use:     "rm <name>",
	Aliases: []string{"delete"},
	Short:   "Delete a saved token no model uses",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		pid := resolveProjectID(modelProject)
		t, err := apiClient().GetModelToken(orgID(), pid, args[0])
		if err != nil {
			return err
		}
		if err := apiClient().DeleteModelToken(orgID(), pid, t.ID); err != nil {
			return err
		}
		fmt.Printf("✔  Token %q deleted.\n", t.Name)
		return nil
	},
}

func init() {
	modelTokenAddCmd.Flags().Bool("every-project", false, "Let every project of the organization use it (admins)")
	modelTokenCmd.AddCommand(modelTokenListCmd, modelTokenAddCmd, modelTokenReplaceCmd, modelTokenRemoveCmd)
}
