package cmd

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/meshploy/packages/client"
	"github.com/spf13/cobra"
)

// meshploy share: a port of this machine, at an address, for named people on
// the mesh or, where allowed, for anyone. The machine must be one you joined
// yourself; the API decides everything else.

var (
	shareNode         string
	shareWith         []string
	sharePublic       bool
	shareName         string
	shareFor          string
	shareUntilStopped bool
	shareAll          bool
)

var shareCmd = &cobra.Command{
	Use:   "share <port>",
	Short: "Share a port of this machine at an address",
	Long: `Share a port of this machine, one you joined to the mesh yourself, at an
address derived from the port and your name:

  meshploy share 3000 --with priya@acme.com     private: you and Priya, on the mesh
  meshploy share 3000 --public --name demo      on the internet, where allowed
  meshploy share 3000 --for 8h                  lasts 8 hours (a day unless you say)
  meshploy share 3000 --until-stopped           lasts until you stop it

Then: meshploy share list, meshploy share stop <share>, meshploy share extend <share>.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		port, err := strconv.Atoi(args[0])
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("%q is not a port", args[0])
		}
		node := shareNode
		if node == "" {
			node = thisMachine()
		}
		sh, err := apiClient().CreatePortShare(orgID(), client.PortShareBody{Node: node, Port: port, With: shareWith,
			Public: sharePublic, Name: shareName, For: shareFor, UntilStopped: shareUntilStopped})
		if err != nil {
			return err
		}
		fmt.Printf("Shared port %d of %s at %s\n", sh.Port, sh.NodeName, sh.URL)
		switch {
		case sh.Public:
			fmt.Println("Anyone with the address can open it.")
		case len(sh.With) > 0:
			fmt.Printf("You and %s can open it, from machines on the mesh.\n", strings.Join(sh.With, ", "))
		default:
			fmt.Println("You can open it, from your machines on the mesh. Name others with --with.")
		}
		fmt.Println(shareEnds(sh))
		return nil
	},
}

var shareListCmd = &cobra.Command{
	Use:   "list",
	Short: "List your shares",
	RunE: func(cmd *cobra.Command, args []string) error {
		shares, err := apiClient().ListPortShares(orgID(), shareAll)
		if err != nil {
			return err
		}
		if len(shares) == 0 {
			fmt.Println("No shares.")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tADDRESS\tMACHINE\tPORT\tWHO\tENDS")
		for _, s := range shares {
			who := "anyone"
			if !s.Public {
				who = strings.Join(append([]string{s.Owner}, s.With...), ", ")
			}
			machine := s.NodeName
			if !s.NodeOnline {
				machine += " (offline)"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", s.ID[:8], s.Hostname, machine, s.Port, who, shareEndsShort(s))
		}
		return w.Flush()
	},
}

var shareStopCmd = &cobra.Command{
	Use:   "stop <share>",
	Short: "Stop a share, by its ID or address",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c := apiClient()
		sh, err := findShare(c, args[0])
		if err != nil {
			return err
		}
		if err := c.StopPortShare(orgID(), sh.ID); err != nil {
			return err
		}
		fmt.Printf("Stopped %s\n", sh.Hostname)
		return nil
	},
}

var shareExtendCmd = &cobra.Command{
	Use:   "extend <share>",
	Short: "Give a share a new end, from now (--for, a day unless you say), or none (--until-stopped)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c := apiClient()
		sh, err := findShare(c, args[0])
		if err != nil {
			return err
		}
		sh, err = c.ExtendPortShare(orgID(), sh.ID, shareFor, shareUntilStopped)
		if err != nil {
			return err
		}
		fmt.Printf("%s: %s\n", sh.Hostname, shareEnds(sh))
		return nil
	},
}

// findShare is one of the caller's shares by its ID, the start of it, or its
// address.
func findShare(c *client.Client, ref string) (*client.PortShare, error) {
	shares, err := c.ListPortShares(orgID(), shareAll)
	if err != nil {
		return nil, err
	}
	ref = strings.TrimPrefix(strings.TrimPrefix(ref, "https://"), "http://")
	var found []client.PortShare
	for _, s := range shares {
		if s.ID == ref || s.Hostname == ref || (len(ref) >= 4 && strings.HasPrefix(s.ID, ref)) {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no share %q of yours: see meshploy share list", ref)
	case 1:
		return &found[0], nil
	}
	return nil, fmt.Errorf("%q matches %d shares: give more of its ID", ref, len(found))
}

// thisMachine is this machine as the API knows it: its node ID from
// node.conf when readable, else its hostname, which is the name it joined
// with.
func thisMachine() string {
	if conf, err := parseDotEnv("/etc/meshploy/node.conf"); err == nil && conf["NODE_ID"] != "" {
		return conf["NODE_ID"]
	}
	host, _ := os.Hostname()
	return host
}

func shareEnds(s *client.PortShare) string {
	if s.ExpiresAt == nil {
		return "It lasts until you stop it: meshploy share stop " + s.ID[:8]
	}
	return fmt.Sprintf("It stops by itself %s (in %s). Longer: meshploy share extend %s --for 7d",
		s.ExpiresAt.Local().Format("Mon 2 Jan 15:04"), time.Until(*s.ExpiresAt).Round(time.Minute), s.ID[:8])
}

func shareEndsShort(s client.PortShare) string {
	if s.ExpiresAt == nil {
		return "when stopped"
	}
	left := time.Until(*s.ExpiresAt)
	if left <= 0 {
		return "now"
	}
	return "in " + left.Round(time.Minute).String()
}

func init() {
	shareCmd.Flags().StringVar(&shareNode, "node", "", "The machine, by ID or name (this machine unless you say)")
	shareCmd.Flags().StringSliceVar(&shareWith, "with", nil, "Email of a member to share with (repeat, or comma-separated)")
	shareCmd.Flags().BoolVar(&sharePublic, "public", false, "Share on the internet, where the organisation allows it")
	shareCmd.Flags().StringVar(&shareName, "name", "", "A public share's address starts with this (the port unless you say)")
	for _, c := range []*cobra.Command{shareCmd, shareExtendCmd} {
		c.Flags().StringVar(&shareFor, "for", "", "How long it lasts, as 30m, 8h or 7d (a day unless you say)")
		c.Flags().BoolVar(&shareUntilStopped, "until-stopped", false, "Keep it until you stop it")
	}
	for _, c := range []*cobra.Command{shareListCmd, shareStopCmd, shareExtendCmd} {
		c.Flags().BoolVar(&shareAll, "all", false, "Everyone's shares (owners and admins)")
	}
	shareCmd.AddCommand(shareListCmd, shareStopCmd, shareExtendCmd)
	rootCmd.AddCommand(shareCmd)
}
