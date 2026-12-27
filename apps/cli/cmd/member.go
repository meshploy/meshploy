package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/meshploy/apps/cli/internal/config"
	"github.com/meshploy/packages/client"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var memberCmd = &cobra.Command{
	Use:   "member",
	Short: "Manage the organisation's members",
}

var removeMachines, revokeAgentTokens []string

var memberRemoveCmd = &cobra.Command{
	Use:   "remove <username|email>",
	Short: "Remove someone from the organisation",
	Long: `Removes someone from the organisation: they lose access to every project here,
and the grants they were given are deleted. Their AI assistant connections here
are disconnected, and their phones leave the network with them. If this is their
only organisation, they are signed out of the console and the CLI everywhere.
Naming yourself leaves the organisation.

Their machines on the mesh and the agent tokens they created can go with them:
name each with --remove-machine and --revoke-agent-token. In a terminal, with
neither, each is offered in turn. What stays is named at the end. A machine is
off the mesh within a minute, or once Headscale answers, and a TCP port
forwarded to it is paused.

A terminal they already have open stays open until it is closed.

It asks before removing anyone. --yes skips these questions, and is needed
outside a terminal.

You are asked for a code from your authenticator app, or your password without
two-factor, when you have not confirmed it was you in the last ` + confirmedFor + `. For
CI, use an agent token (MESHPLOY_TOKEN=magt-...): a service account, no AI
needed.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		yes, _ := cmd.Flags().GetBool("yes")
		interactive := term.IsTerminal(int(os.Stdin.Fd()))
		said, err := removeMember(apiClient(), orgID(), args[0], memberRemoval{machines: removeMachines, tokens: revokeAgentTokens, yes: yes},
			interactive, bufio.NewScanner(os.Stdin))
		if err == nil {
			fmt.Println(said)
		}
		return err
	},
}

func init() {
	memberRemoveCmd.Flags().StringArrayVar(&removeMachines, "remove-machine", nil, "One of their machines on the mesh that leaves it with them (name or id; repeat)")
	memberRemoveCmd.Flags().StringArrayVar(&revokeAgentTokens, "revoke-agent-token", nil, "An agent token they created that is revoked (name or id; repeat)")
	memberRemoveCmd.Flags().BoolP("yes", "y", false, "Skip confirmation")
	memberCmd.AddCommand(memberRemoveCmd)
	rootCmd.AddCommand(memberCmd)
}

// memberRemoval is what was named to go with the person removed, and whether to
// go ahead without asking.
type memberRemoval struct {
	machines, tokens []string
	yes              bool
}

// removeMember removes ref from org with what was named, offering each of
// their machines and tokens in turn when nothing was named and interactive.
// When the API asks the person to confirm it is them, it asks for it on a
// terminal, and says what to use instead elsewhere.
func removeMember(c *client.Client, org, ref string, named memberRemoval, interactive bool, sc *bufio.Scanner) (string, error) {
	members, err := c.ListMembers(org)
	if err != nil {
		return "", err
	}
	// An email first: someone else's username may be spelled like it.
	i := slices.IndexFunc(members, func(m client.OrgMember) bool { return m.UserID == ref || strings.EqualFold(m.UserEmail, ref) })
	if i < 0 {
		i = slices.IndexFunc(members, func(m client.OrgMember) bool { return m.UserName == ref })
	}
	if i < 0 {
		return "", fmt.Errorf("no member %q in this organisation", ref)
	}
	who := members[i]
	// An agent is the only member with no email.
	if who.UserEmail == "" {
		return "", errors.New("an agent is not removed as a member: delete it on the Connectors page, which ends its keys too")
	}
	// Before the removal, which may end this login.
	me, err := c.Me()
	if err != nil {
		return "", err
	}
	self := me.ID == who.UserID

	theirs, err := c.Theirs(org, who.UserID)
	if err != nil {
		return "", err
	}
	var take client.MemberLeaving
	if take.Nodes, err = client.Pick(theirs.Machines, named.machines, "machines on the mesh"); err != nil {
		return "", err
	}
	if take.AgentTokens, err = client.Pick(theirs.Tokens, named.tokens, "agent tokens"); err != nil {
		return "", err
	}
	if !named.yes {
		if !interactive {
			return "", errors.New("removing someone asks to confirm, which needs a terminal: pass --yes to go ahead without")
		}
		if len(named.machines)+len(named.tokens) == 0 {
			take.Nodes = offer(sc, theirs.Machines, "Take %s off the mesh?")
			take.AgentTokens = offer(sc, theirs.Tokens, "Revoke the agent token %s?")
		}
		// Last, so that giving up on any question removes nobody.
		question := fmt.Sprintf("Remove %s (%s) from the organisation?", who.UserName, who.UserEmail)
		if self {
			question = "Leave the organisation? If it is your only one, you are signed out of the console and the CLI everywhere."
		}
		if !saysYes(sc, question) {
			return "Aborted.", nil
		}
	}

	took, err := c.RemoveMember(org, who.UserID, take)
	if errors.Is(err, client.ErrReauthRequired) {
		if !interactive {
			return "", errors.New("removing someone needs you to confirm it's you, which needs a terminal: run meshploy auth confirm in one first, then try again. For CI, use the token of an agent (MESHPLOY_TOKEN=magt-...) allowed, on its page, to do what asks to confirm: a service account, no AI needed")
		}
		if err := confirmItsYou(c, sc); err != nil {
			return "", err
		}
		took, err = c.RemoveMember(org, who.UserID, take)
	}
	if err != nil {
		return "", err
	}
	said := theirs.Removed(who.UserName, took)
	if self {
		if err := forgetOrg(org); err != nil {
			fmt.Fprintln(os.Stderr, "warning:", err)
		}
		said += " If it was your only organisation, you are signed out of the console and the CLI everywhere."
	}
	return said, nil
}

// forgetOrg stops the saved login from acting on org, which its person left:
// the next command finds the one they have, or says to choose.
func forgetOrg(org string) error {
	saved, err := config.Load()
	if err != nil || saved.OrgID != org || saved.Token != loadedCfg.Token {
		return err
	}
	saved.OrgID = ""
	return config.Save(saved)
}

// saysYes asks question, no unless answered yes.
func saysYes(sc *bufio.Scanner, question string) bool {
	answer := strings.ToLower(prompt(sc, question+" [y/N]"))
	return answer == "y" || answer == "yes"
}

// offer asks about each item, no unless answered yes: what is taken away is
// chosen, never taken by pressing Enter. It returns the ids chosen.
func offer(sc *bufio.Scanner, items []client.Leaving, question string) []string {
	var ids []string
	for _, it := range items {
		if saysYes(sc, fmt.Sprintf(question, it.Label)) {
			ids = append(ids, it.ID)
		}
	}
	return ids
}
