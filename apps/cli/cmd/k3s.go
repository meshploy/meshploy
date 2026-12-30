package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/meshploy/apps/cli/internal/k3s"
	"github.com/meshploy/packages/hostagent"
	"github.com/spf13/cobra"
)

// Seams replaced by tests.
var (
	k3sReleasesURL = "https://raw.githubusercontent.com/meshploy/meshploy/main/deploy/k3s/versions.json"
	k3sCluster     = func() k3s.Cluster { return k3sHost() }
	k3sBlockers    = func(r k3s.Release) []string { return k3sHost().Blockers(r, Version, backupRunning()) }
	k3sBusy        = func() string { return k3sHost().Busy(backupRunning()) }
	// Ten minutes: nodeSwap's timer, which undoes a machine nobody confirmed,
	// must stay longer.
	k3sTries = 60
	k3sWait  = 10 * time.Second
)

func backupRunning() bool { return hostagent.BackupRunning(hostagent.Local(hostDir), time.Now()) }

func k3sHost() *k3s.Host {
	return &k3s.Host{
		Run: func(input, name string, args ...string) (string, error) {
			c := exec.Command(name, args...)
			c.Stdin = strings.NewReader(input)
			var stderr strings.Builder
			c.Stderr = &stderr
			out, err := c.Output()
			if err != nil {
				return string(out) + stderr.String(), err
			}
			return string(out), nil
		},
		Fetch: func(url, dest, sha256 string) error { return downloadReplace("", url, dest, sha256) },
	}
}

var k3sCmd = &cobra.Command{
	Use:   "k3s",
	Short: "Keep this server's k3s up to date",
}

var k3sUpgradeCmd = &cobra.Command{
	Use:   "upgrade",
	Short: "Move the cluster to the next k3s release Meshploy has validated",
	Long: `Move the cluster to the next k3s release Meshploy has validated: the server
first, then each machine that is on, one by one. Apps keep running.

Nothing starts unless every check passes; --check runs them alone. If the
server, a machine or an app does not come back as it was, the whole cluster
returns to the release it had.

A cluster several minors behind moves one minor each time.

A machine that was off catches up by itself once it is back. --catch-up <name>
does it now, for that machine or any other older than the server.

Must be run as root on the gateway server (sudo meshploy k3s upgrade).`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if os.Getuid() != 0 {
			return errors.New("k3s upgrade requires root; re-run with sudo")
		}
		var o k3sOptions
		o.check, _ = cmd.Flags().GetBool("check")
		o.patchOnly, _ = cmd.Flags().GetBool("patch")
		o.releases, _ = cmd.Flags().GetString("releases")
		o.catchUp, _ = cmd.Flags().GetString("catch-up")
		o.to, _ = cmd.Flags().GetString("to")
		o.requestedBy, _ = cmd.Flags().GetString("requested-by")
		return k3sUpgrade(cmd.OutOrStdout(), o)
	},
}

var errAnotherUpgrade = errors.New("another upgrade is running on this server")

type k3sOptions struct {
	check bool
	// patchOnly stays on the same Kubernetes minor, as an upgrade nobody is
	// watching does.
	patchOnly bool
	releases  string
	// catchUp names one machine to bring to the server's release.
	catchUp string
	// to is the release whoever asked was shown: another one is refused.
	to          string
	requestedBy string
}

func k3sUpgrade(out io.Writer, o k3sOptions) error {
	// The updater's lock: an upgrade of Meshploy restarts k3s too.
	if err := os.MkdirAll(upgradeDir, 0o755); err != nil {
		return err
	}
	unlock, ok, err := lockUpgrade(filepath.Join(upgradeDir, "lock"))
	if err != nil {
		return err
	}
	if !ok {
		return errAnotherUpgrade
	}
	defer unlock()
	if err := noK3sUpgrade(); err != nil {
		return err
	}

	list, err := k3sReleases(o.releases)
	if err != nil {
		return err
	}
	current := k3sRelease()
	if o.catchUp != "" {
		return k3sCatchUp(out, o.catchUp, list)
	}
	next := k3s.Next(list, current, o.patchOnly, Version)
	if err := isK3sAsked(next, o.to); err != nil {
		return err
	}
	if next == nil {
		fmt.Fprintf(out, "✔  k3s %s: no newer validated release.\n", current)
		return nil
	}
	fmt.Fprintf(out, "k3s %s → %s\n", current, next.K3s)

	if why := k3sBlockers(*next); len(why) > 0 {
		return fmt.Errorf("k3s cannot be updated now:\n  - %s", strings.Join(why, "\n  - "))
	}
	if o.check {
		fmt.Fprintln(out, "✔  Every check passes. Nothing was changed.")
		return nil
	}

	st := &k3s.State{ID: newUpgradeID(), State: k3s.Running, From: current, To: next.K3s, RequestedBy: cmp.Or(o.requestedBy, "cli"), StartedAt: nowRFC3339()}
	if last, err := readK3sRun(); err == nil && last != nil {
		st.Skipped, st.Reboot = last.Skipped, last.Reboot
	}
	err = runK3s(out, st, func(u *k3s.Upgrader) error { return u.Upgrade(st, *next) })
	if err != nil {
		if st.RolledBack {
			return fmt.Errorf("the cluster is back on %s: %w", st.From, err)
		}
		return err
	}
	fmt.Fprintf(out, "✔  The cluster runs k3s %s\n", next.K3s)
	for _, name := range st.Skipped {
		fmt.Fprintf(out, "   %s was off: it still has its earlier release\n", name)
	}
	for name := range st.Reboot {
		fmt.Fprintf(out, "   Restart %s to finish: its kernel still applies the earlier security rules\n", name)
	}
	return nil
}

// isK3sAsked refuses to move to another release than the one asked for: the
// list may have changed since it was shown.
func isK3sAsked(next *k3s.Release, asked string) error {
	if asked == "" || next != nil && next.K3s == asked {
		return nil
	}
	return fmt.Errorf("%s is no longer the release this server moves to: look at what is offered now", asked)
}

// k3sCatchUp brings a machine on another release than the server's to it: one
// that was off during the last upgrade, or went off before it could go back.
func k3sCatchUp(out io.Writer, name string, list []k3s.Release) error {
	st, err := readK3sRun()
	if err != nil {
		return err
	}
	cluster := k3sCluster()
	nodes, err := cluster.Nodes()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(nodes, func(n k3s.Node) bool { return n.Name == name && !n.Server })
	server := slices.IndexFunc(nodes, func(n k3s.Node) bool { return n.Server })
	if i < 0 || server < 0 {
		return fmt.Errorf("the cluster has no machine named %s that joined this server", name)
	}
	version := nodes[server].Version
	if nodes[i].Version == version {
		fmt.Fprintf(out, "✔  %s runs k3s %s already\n", name, version)
		return nil
	}
	if why := k3sBusy(); why != "" {
		return errors.New(why)
	}
	if k3s.Compare(nodes[i].Version, version) > 0 {
		fmt.Fprintf(out, "Taking %s back to %s\n", name, version)
		return cluster.RevertNode(name, version)
	}
	r := slices.IndexFunc(list, func(r k3s.Release) bool { return r.K3s == version })
	if r < 0 {
		return fmt.Errorf("the server runs %s, which is not among the validated releases", version)
	}
	if st == nil {
		st = &k3s.State{ID: newUpgradeID(), State: k3s.Succeeded, From: nodes[i].Version, To: version, RequestedBy: "cli", StartedAt: nowRFC3339()}
	}
	return runK3s(out, st, func(u *k3s.Upgrader) error { return u.CatchUp(st, nodes[i], list[r]) })
}

func k3sReleases(file string) ([]k3s.Release, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		return k3s.ParseReleases(b)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Get(k3sReleasesURL)
	if err != nil {
		return nil, fmt.Errorf("read the validated k3s releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read the validated k3s releases: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return k3s.ParseReleases(b)
}

// runK3s runs do with st on disk and beating, so a reader can tell a long step
// from a run that died.
func runK3s(out io.Writer, st *k3s.State, do func(*k3s.Upgrader) error) error {
	if err := os.MkdirAll(hostagent.StateDir(hostDir), 0o755); err != nil {
		return err
	}
	var mu sync.Mutex // of saved, and of the file
	saved := *st
	write := func() error {
		saved.HeartbeatAt = nowRFC3339()
		return writeHostJSON(k3sRunPath(), saved)
	}
	warn := func(err error) {
		if err != nil {
			fmt.Fprintf(out, "warning: %v\n", err)
		}
	}
	save := func(s k3s.State) {
		mu.Lock()
		defer mu.Unlock()
		if s.Step != "" && s.Step != saved.Step {
			fmt.Fprintf(out, "▸ %s\n", s.Step)
		}
		// The run goes on changing its own while the heartbeat writes these.
		s.Skipped, s.Was, s.Reboot = slices.Clone(s.Skipped), maps.Clone(s.Was), maps.Clone(s.Reboot)
		saved = s
		warn(write())
	}
	// What has to go back must be on disk before anything moves.
	if err := write(); err != nil {
		return err
	}
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(upgradeHeartbeat)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				mu.Lock()
				warn(write())
				mu.Unlock()
			}
		}
	}()
	err := do(&k3s.Upgrader{Cluster: k3sCluster(), Save: save, Tries: k3sTries, Wait: k3sWait})
	close(done)
	<-stopped
	st.FinishedAt = nowRFC3339()
	save(*st)
	return err
}

func k3sRunPath() string {
	return filepath.Join(hostagent.StateDir(hostDir), hostagent.K3sRunFile)
}

func readK3sRun() (*k3s.State, error) {
	st, err := hostagent.ReadK3sRun(hostagent.Local(hostDir))
	if err != nil {
		return nil, fmt.Errorf("read the last k3s upgrade: %w", err)
	}
	return st, nil
}

// upgradeRunning is whether an upgrade, of k3s or of Meshploy, holds the lock.
func upgradeRunning() (bool, error) {
	unlock, ok, err := lockUpgrade(filepath.Join(upgradeDir, "lock"))
	if ok {
		unlock()
	}
	return !ok, err
}

// noK3sUpgrade refuses what must not run while k3s moves to another release.
func noK3sUpgrade() error {
	st, err := readK3sRun()
	if err != nil {
		return err
	}
	if st != nil && st.State == k3s.Running {
		return errors.New("a k3s upgrade is running, or was interrupted and is being taken back by the host agent; try again in a few minutes")
	}
	return nil
}

// takeBackInterrupted returns the cluster to the release it had when an
// upgrade stopped halfway: the server restarted, or its run was killed. The
// run holds the lock for as long as it lives, so a free lock is what says it
// is gone. It reports whether there was one.
func takeBackInterrupted(out io.Writer) (bool, error) {
	if st, err := readK3sRun(); err != nil || st == nil || st.State != k3s.Running {
		return false, err
	}
	unlock, ok, err := lockUpgrade(filepath.Join(upgradeDir, "lock"))
	if err != nil || !ok {
		return false, err
	}
	defer unlock()
	st, err := readK3sRun()
	if err != nil || st == nil || st.State != k3s.Running {
		return false, err
	}
	return true, runK3s(out, st, func(u *k3s.Upgrader) error {
		return u.TakeBack(st, errors.New("the upgrade was interrupted"))
	})
}

func init() {
	k3sUpgradeCmd.Flags().Bool("check", false, "Run the checks and change nothing")
	k3sUpgradeCmd.Flags().String("releases", "", "Read the validated releases from this file")
	k3sUpgradeCmd.Flags().Bool("patch", false, "Stay on the same Kubernetes minor")
	k3sUpgradeCmd.Flags().String("catch-up", "", "Bring only this machine to the server's release")
	k3sUpgradeCmd.Flags().String("to", "", "Refuse if the next release is not this one")
	k3sUpgradeCmd.Flags().String("requested-by", "", "Who asked for the upgrade")
	for _, f := range []string{"releases", "to", "requested-by"} {
		_ = k3sUpgradeCmd.Flags().MarkHidden(f)
	}
	k3sCmd.AddCommand(k3sUpgradeCmd)
	rootCmd.AddCommand(k3sCmd)
}
