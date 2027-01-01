package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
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
	k3sBlockers    = func(r k3s.Release) []string {
		why := k3sHost().Blockers(r, Version, workOnHost())
		if api := k3sAPIBlocks(); api != "" {
			why = append([]string{api}, why...)
		}
		return why
	}
	k3sBusy = func() string { return k3sHost().Busy(workOnHost()) }
	// Ten minutes: nodeSwap's timer, which undoes a machine nobody confirmed,
	// must stay longer.
	k3sTries = 60
	k3sWait  = 10 * time.Second
	// k3sHeldAfter is when the API surely holds changes and backups back, once
	// a run is on disk. Longer than its k3sHoldEvery (packages/server/service).
	k3sHeldAfter = 5 * time.Second
)

var errInterrupted = errors.New("the upgrade was interrupted")

// errNotBack refuses another upgrade, which would forget what is left to take back.
var errNotBack = errors.New("the last k3s upgrade failed and not everything went back: once the cause is fixed, run sudo meshploy k3s rollback")

var errNotTheServer = errors.New("this machine does not run the cluster's server: run it on the gateway")

// cutByK3s are the host agent's requests that an upgrade of k3s would cut, and
// what they are.
var cutByK3s = map[string]string{
	hostagent.RequestMigratePrepare:  "a Dokploy migration",
	hostagent.RequestMigrateMove:     "a Dokploy migration",
	hostagent.RequestMigrateCutover:  "a Dokploy migration",
	hostagent.RequestMigrateRollback: "a Dokploy migration",
	hostagent.RequestMigrateFinish:   "a Dokploy migration",
	hostagent.RequestRegistryGC:      "the registry's cleanup",
}

// workOnHost is what runs here that an upgrade of k3s would cut and that does
// not show in the cluster.
func workOnHost() string {
	host := hostagent.Local(hostDir)
	if hostagent.BackupRunning(host, time.Now()) {
		return "a backup or a restore"
	}
	unlock, ok, _ := lockUpgrades(migrationLock)
	if !ok {
		return "a Dokploy migration"
	}
	unlock()
	agent, _, _ := hostagent.ReadState(host)
	requests, _ := hostagent.RequestStatuses(host)
	for _, r := range requests {
		// One started before this host agent died with the earlier one.
		if r.State == hostagent.RequestRunning && cutByK3s[r.Type] != "" && agent != nil && !r.StartedAt.Before(agent.StartedAt) {
			return cutByK3s[r.Type]
		}
	}
	return ""
}

// k3sAPIBlocks is why the API that runs could not hold changes and backups back
// during an upgrade: the CLI is updated first, and can be newer.
func k3sAPIBlocks() string {
	if !fileExists(filepath.Join(meshployInstDir, ".env")) {
		return "" // k3s without Meshploy, as scripts/k3s-check tries it
	}
	url := upgradeHealthURL
	if isEdgeInstall() {
		// The API elsewhere learns of the upgrade from the cluster agent, which
		// an earlier release does not tell it.
		if exec.Command(clusterAgentPath, "holds-for-k3s").Run() != nil {
			return "Update Meshploy first, with sudo meshploy server-upgrade: this server's cluster agent is too old to hold changes and backups back meanwhile."
		}
		url = readEnvVar("MESHPLOY_API_URL") + "/health"
	}
	resp, err := getAsset("", url, 10*time.Second)
	if err != nil {
		return "Meshploy's API does not answer, and has to hold changes back meanwhile."
	}
	defer resp.Body.Close()
	var health struct {
		HoldsForK3s bool `json:"holds_for_k3s"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&health) != nil || !health.HoldsForK3s {
		return "Update Meshploy first: its API is too old to hold changes and backups back meanwhile."
	}
	return ""
}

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
		o.request, _ = cmd.Flags().GetString("request")
		return k3sUpgradeAsked(cmd.OutOrStdout(), o)
	},
}

var k3sRollbackCmd = &cobra.Command{
	Use:   "rollback",
	Short: "Finish taking back an upgrade of k3s that failed or was cut short",
	Long: `Take the cluster back to the k3s it had, when an upgrade could not do it: one
that failed and left a machine behind, or one cut short while the host agent,
which takes it back by itself, does not run.

An upgrade that succeeded is not undone. After one to another Kubernetes minor,
the cluster's database goes back too, and what changed in it since is lost.

Must be run as root on the gateway server (sudo meshploy k3s rollback).`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if os.Getuid() != 0 {
			return errors.New("k3s rollback requires root; re-run with sudo")
		}
		return k3sRollback(cmd.OutOrStdout())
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
	// request is the console's request this answers, and the run's ID.
	request string
}

// k3sUpgradeAsked is k3sUpgrade, and tells the request what kept it from
// starting: one that did start says how it went in its run.
func k3sUpgradeAsked(out io.Writer, o k3sOptions) error {
	err := k3sUpgrade(out, o)
	if err == nil || o.request == "" {
		return err
	}
	if st, _ := readK3sRun(); st != nil && st.ID == o.request {
		return err
	}
	req, _ := hostagent.ReadRequestStatus(hostagent.Local(hostDir), o.request)
	if req == nil {
		return err
	}
	now := time.Now().UTC()
	oneLine := strings.Join(strings.Fields(err.Error()), " ") // each blocker has its own
	req.State, req.Error, req.FinishedAt = hostagent.RequestFailed, clipLine(oneLine), &now
	return errors.Join(err, writeHostJSON(filepath.Join(hostagent.RequestsDir(hostDir), req.ID+".json"), req))
}

func k3sUpgrade(out io.Writer, o k3sOptions) error {
	unlock, err := takeK3s()
	if err != nil {
		return err
	}
	defer unlock()
	if !k3sInstalled() {
		return errNotTheServer
	}

	list, err := k3sReleases(o.releases)
	if err != nil {
		return err
	}
	current := k3sRelease()
	if o.catchUp != "" {
		return k3sCatchUp(out, o.catchUp, list)
	}
	if err := noK3sLeftBehind(); err != nil {
		return err
	}
	next := k3s.Next(list, current, o.patchOnly, Version)
	if err := checkAskedRelease(next, o.to); err != nil {
		return err
	}
	if first := k3s.OutOfReach(list, current); first != "" {
		return fmt.Errorf("k3s %s is too old: the validated releases start at %s, and Kubernetes moves one minor at a time", current, first)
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

	st := &k3s.State{ID: cmp.Or(o.request, newUpgradeID()), State: k3s.Running, From: current, To: next.K3s, RequestedBy: cmp.Or(o.requestedBy, "cli"), StartedAt: nowRFC3339()}
	if last, err := readK3sRun(); err == nil && last != nil {
		st.Skipped, st.Reboot, st.RebootBefore = last.Skipped, last.Reboot, maps.Clone(last.Reboot)
	}
	err = startK3s(out, st, k3sBusy, func(u *k3s.Upgrader) error { return u.Upgrade(st, *next) })
	if err != nil {
		if st.RolledBack {
			return fmt.Errorf("the cluster is back on %s: %w", st.From, err)
		}
		return errors.Join(err, noK3sLeftBehind())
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

// noK3sLeftBehind refuses while an upgrade that failed left something behind.
func noK3sLeftBehind() error {
	st, err := readK3sRun()
	if err == nil && notAllBack(st) {
		err = errNotBack
	}
	return err
}

func notAllBack(st *k3s.State) bool {
	return st != nil && st.State == k3s.Failed && !st.RolledBack
}

// checkAskedRelease refuses to move to another release than the one asked for: the
// list may have changed since it was shown.
func checkAskedRelease(next *k3s.Release, asked string) error {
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
	server, ok := k3s.Server(nodes)
	if i < 0 || !ok {
		return fmt.Errorf("the cluster has no machine named %s that joined this server", name)
	}
	version := server.Version
	if nodes[i].Version == version {
		fmt.Fprintf(out, "✔  %s runs k3s %s already\n", name, version)
		return nil
	}
	if !nodes[i].Ready {
		return fmt.Errorf("%s is off: turn it on first", name)
	}
	if why := cmp.Or(k3sAPIBlocks(), k3sBusy()); why != "" {
		return errors.New(why)
	}
	if st == nil {
		st = &k3s.State{ID: newUpgradeID(), State: k3s.Succeeded, From: nodes[i].Version, To: version, RequestedBy: "cli", StartedAt: nowRFC3339()}
	}
	if k3s.Compare(nodes[i].Version, version) > 0 {
		k3s.BeginCatchUp(st, name, version)
		return startK3s(out, st, k3sBusy, func(u *k3s.Upgrader) error { return u.SendBack(st, nil) })
	}
	// The server may still go back, and no machine may be newer than it.
	if err := noK3sLeftBehind(); err != nil {
		return err
	}
	r := slices.IndexFunc(list, func(r k3s.Release) bool { return r.K3s == version })
	if r < 0 {
		return fmt.Errorf("the server runs %s, which is not among the validated releases", version)
	}
	k3s.BeginCatchUp(st, name, nodes[i].Version)
	return startK3s(out, st, k3sBusy, func(u *k3s.Upgrader) error { return u.CatchUp(st, nodes[i], list[r]) })
}

func k3sReleases(file string) ([]k3s.Release, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		return k3s.ParseReleases(b)
	}
	resp, err := getAsset("", k3sReleasesURL, 15*time.Second)
	if err != nil {
		return nil, fmt.Errorf("read the validated k3s releases: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return k3s.ParseReleases(b)
}

// startK3s is runK3s for what may wait. A backup or a build can start between
// the checks and the moment the API knows of the run, so it looks once more
// then; what it finds puts the last run back as if this one had not been asked.
func startK3s(out io.Writer, st *k3s.State, look func() string, do func(*k3s.Upgrader) error) error {
	last, err := readK3sRun()
	if err != nil {
		return err
	}
	busy := ""
	err = runK3s(out, st, func(u *k3s.Upgrader) error {
		time.Sleep(k3sHeldAfter)
		if busy = look(); busy != "" {
			return errors.New(busy)
		}
		return do(u)
	})
	if busy == "" {
		return err
	}
	if last == nil {
		return errors.Join(err, os.Remove(k3sRunPath()))
	}
	return errors.Join(err, writeHostJSON(k3sRunPath(), last))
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
	warn := sayOnce(out, "warning: ")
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

// sayOnce prints an error when it starts, and not again until it is over.
func sayOnce(out io.Writer, prefix string) func(error) {
	failing := false
	return func(err error) {
		if err != nil && !failing {
			fmt.Fprintf(out, "%s%v\n", prefix, err)
		}
		failing = err != nil
	}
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

// lockK3s keeps every upgrade of Meshploy out, the updater's and one typed.
func lockK3s() (unlock func(), ok bool, err error) {
	return lockUpgrades(updaterLock, serverUpgradeLock)
}

// takeK3s is lockK3s for what changes or restarts k3s, refused when an upgrade
// of it runs or was cut short.
func takeK3s() (unlock func(), err error) {
	unlock, ok, err := lockK3s()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errAnotherUpgrade
	}
	if err := noK3sUpgrade(); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// upgradeRunning is whether an upgrade, of k3s or of Meshploy, is under way.
func upgradeRunning() (bool, error) {
	unlock, ok, err := lockK3s()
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
		return errors.New("a k3s upgrade is running, or was interrupted and is being taken back by the host agent; try again in a few minutes. If the host agent does not run, take it back with sudo meshploy k3s rollback")
	}
	return nil
}

// keepK3sOut refuses while k3s moves to another release, and otherwise keeps it
// from starting to until done is called.
func keepK3sOut() (done func(), err error) {
	if done, err = shareLock(migrationLock); err != nil {
		return nil, err
	}
	if err := noK3sUpgrade(); err != nil {
		done()
		return nil, err
	}
	return done, nil
}

// takeBackInterrupted returns the cluster to the release it had when an
// upgrade stopped halfway: the server restarted, or its run was killed. The
// run holds the lock for as long as it lives, so a free lock is what says it
// is gone. It reports whether there was one.
func takeBackInterrupted(out io.Writer) (bool, error) {
	if st, err := readK3sRun(); err != nil || st == nil || st.State != k3s.Running {
		return false, err
	}
	unlock, ok, err := lockK3s()
	if err != nil || !ok {
		return false, err
	}
	defer unlock()
	st, err := readK3sRun()
	if err != nil || st == nil || st.State != k3s.Running {
		return false, err
	}
	return true, runK3s(out, st, func(u *k3s.Upgrader) error { return u.TakeBack(st, errInterrupted) })
}

// k3sRollback takes back by hand an upgrade that was interrupted, or that
// failed and could not go back.
func k3sRollback(out io.Writer) error {
	if !k3sInstalled() {
		return errNotTheServer
	}
	unlock, ok, err := lockK3s()
	if err != nil {
		return err
	}
	if !ok {
		return errAnotherUpgrade
	}
	defer unlock()
	st, err := readK3sRun()
	if err != nil {
		return err
	}
	if st == nil || st.CatchUp == nil && (st.State == k3s.Succeeded || st.State == k3s.Failed && st.RolledBack) {
		fmt.Fprintln(out, "✔  Nothing to take back: no upgrade was cut short, or failed without going back.")
		return nil
	}
	// Refused for what it would cut, but not for a cluster that is down.
	busy := func() string {
		if why := k3sBusy(); why != k3s.NoAnswer {
			return why
		}
		return ""
	}
	if why := busy(); why != "" {
		return errors.New(why)
	}
	why := errInterrupted.Error()
	if st.State == k3s.Failed {
		// The first line is what failed, the others what did not go back.
		why, _, _ = strings.Cut(st.Error, "\n")
	}
	st.State = k3s.Running
	if one := st.CatchUp; one != nil {
		if err := startK3s(out, st, busy, func(u *k3s.Upgrader) error { return u.SendBack(st, nil) }); err != nil {
			return err
		}
		fmt.Fprintf(out, "✔  %s is back on k3s %s\n", one.Machine, one.Back)
		return nil
	}
	if err := startK3s(out, st, busy, func(u *k3s.Upgrader) error { return u.TakeBack(st, errors.New(why)) }); !st.RolledBack {
		return err
	}
	fmt.Fprintf(out, "✔  The cluster is back on k3s %s\n", st.From)
	return nil
}

func init() {
	k3sUpgradeCmd.Flags().Bool("check", false, "Run the checks and change nothing")
	k3sUpgradeCmd.Flags().String("releases", "", "Read the validated releases from this file")
	k3sUpgradeCmd.Flags().Bool("patch", false, "Stay on the same Kubernetes minor")
	k3sUpgradeCmd.Flags().String("catch-up", "", "Bring only this machine to the server's release")
	k3sUpgradeCmd.Flags().String("to", "", "Refuse if the next release is not this one")
	k3sUpgradeCmd.Flags().String("requested-by", "", "Who asked for the upgrade")
	k3sUpgradeCmd.Flags().String("request", "", "The console's request this answers")
	for _, f := range []string{"releases", "to", "requested-by", "request"} {
		_ = k3sUpgradeCmd.Flags().MarkHidden(f)
	}
	k3sUpgradeCmd.MarkFlagsMutuallyExclusive("check", "catch-up")
	k3sCmd.AddCommand(k3sUpgradeCmd, k3sRollbackCmd)
	rootCmd.AddCommand(k3sCmd)
}
