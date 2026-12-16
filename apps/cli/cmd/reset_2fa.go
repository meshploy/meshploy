package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

// resetTwoFactorScript runs the API's own reset-2fa command in its container.
// The database's address is passed under another name with DATABASE_URL empty:
// an API image from before the command ignores its arguments, and stops there
// instead of starting a second API.
const resetTwoFactorScript = `RESET_2FA_DATABASE_URL="$DATABASE_URL" DATABASE_URL= exec ./api reset-2fa "$1"`

var resetTwoFactorCmd = &cobra.Command{
	Use:   "reset-2fa <email>",
	Short: "Turn off two-factor sign-in for someone who lost their phone and recovery codes",
	Long: `Turns off two-factor sign-in for the person who signs in with <email>, the
owner included. Run it as root on the server the API runs on.

Their password does not change and is still asked for. They are signed out of
the console everywhere, and their organization's notification channels are told.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if os.Getuid() != 0 {
			return fmt.Errorf("reset-2fa requires root; re-run with sudo")
		}
		if isEdgeInstall() {
			return fmt.Errorf("this server runs a cluster's edge only: run reset-2fa on the machine the API runs on")
		}
		yes, _ := cmd.Flags().GetBool("yes")
		return resetTwoFactor(cmd.InOrStdin(), cmd.OutOrStdout(), detectContainerRuntime(), args[0], yes)
	},
}

func resetTwoFactor(in io.Reader, w io.Writer, runtime, email string, yes bool) error {
	if !composeRunning(runtime, "api") {
		return fmt.Errorf("the API is not running: start it with `cd %s && %s compose up -d api`", meshployInstDir, runtime)
	}
	if !yes {
		fmt.Fprintf(w, "Turn off two-factor sign-in for %s? Their password alone will sign them in. [y/N]: ", email)
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if !strings.EqualFold(strings.TrimSpace(answer), "y") {
			fmt.Fprintln(w, "Aborted.")
			return nil
		}
	}
	out, err := runtimeOutput(meshployInstDir, runtime, "compose", "exec", "-T", "api", "sh", "-c", resetTwoFactorScript, "sh", email)
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return err
		}
		said := string(exit.Stderr)
		if _, why, ok := strings.Cut(said, "reset-2fa: "); ok {
			return errors.New(strings.TrimSpace(why))
		}
		if strings.Contains(said, "DATABASE_URL") {
			return fmt.Errorf("this server's API is too old for reset-2fa: run `sudo meshploy server-upgrade` first")
		}
		return fmt.Errorf("reset-2fa: %w: %s", err, lastLines(said, 3))
	}
	fmt.Fprintf(w, "✔  Two-factor sign-in is off for %s. They sign in with their password, and can turn it on again on their Account page.\n", strings.TrimSpace(string(out)))
	return nil
}

func init() {
	resetTwoFactorCmd.Flags().BoolP("yes", "y", false, "Do not ask for confirmation")
	rootCmd.AddCommand(resetTwoFactorCmd)
}
