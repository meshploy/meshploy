package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	k3sBlockers    = func(r k3s.Release) []string { return k3sHost().Blockers(r, Version) }
	k3sTries       = 60
	k3sWait        = 10 * time.Second
)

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
		o.requestedBy, _ = cmd.Flags().GetString("requested-by")
		return k3sUpgrade(cmd.OutOrStdout(), o)
	},
}

type k3sOptions struct {
	check bool
	// patchOnly stays on the same Kubernetes minor, as an upgrade nobody is
	// watching does.
	patchOnly bool
	releases  string
	// catchUp names one machine to bring to the server's release.
	catchUp     string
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
		return errors.New("another upgrade is running on this server")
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
	next := k3s.Next(list, current, o.patchOnly)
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

// k3sCatchUp brings a machine the last upgrade left on another release to the
// server's: one that was off then, or that went off before it could go back.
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
	if st == nil || i < 0 || server < 0 {
		return fmt.Errorf("%s is not a machine the last upgrade left behind", name)
	}
	version := nodes[server].Version
	if k3s.Compare(nodes[i].Version, version) > 0 {
		fmt.Fprintf(out, "Taking %s back to %s\n", name, version)
		return cluster.RevertNode(name)
	}
	r := slices.IndexFunc(list, func(r k3s.Release) bool { return r.K3s == version })
	if r < 0 {
		return fmt.Errorf("%s is no longer among the validated releases", version)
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
	var mu sync.Mutex
	saved, step := *st, ""
	save := func(s k3s.State) {
		mu.Lock()
		defer mu.Unlock()
		if s.Step != "" && s.Step != step {
			fmt.Fprintf(out, "▸ %s\n", s.Step)
		}
		saved, step = s, s.Step
		saved.HeartbeatAt = nowRFC3339()
		if err := writeHostJSON(k3sRunPath(), saved); err != nil {
			fmt.Fprintf(out, "warning: %v\n", err)
		}
	}
	// What has to go back must be on disk before anything moves.
	if err := writeHostJSON(k3sRunPath(), saved); err != nil {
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
				s := saved
				mu.Unlock()
				save(s)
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
	b, err := os.ReadFile(k3sRunPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st k3s.State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("read the last k3s upgrade: %w", err)
	}
	return &st, nil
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
	k3sUpgradeCmd.Flags().String("catch-up", "", "Bring this machine to the server's release")
	k3sUpgradeCmd.Flags().String("requested-by", "", "Who asked for the upgrade")
	for _, f := range []string{"releases", "catch-up", "requested-by"} {
		_ = k3sUpgradeCmd.Flags().MarkHidden(f)
	}
	k3sCmd.AddCommand(k3sUpgradeCmd)
	rootCmd.AddCommand(k3sCmd)
}
