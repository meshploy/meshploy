package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/meshploy/apps/cli/internal/k3s"
	"github.com/meshploy/packages/hostagent"
)

const (
	// k3sUpgradeUnit is the transient unit an upgrade nobody typed runs as: it must
	// outlive the host agent that starts it.
	k3sUpgradeUnit = "meshploy-k3s-upgrade.service"

	k3sReportEvery   = time.Minute
	k3sReleasesEvery = 24 * time.Hour
	k3sReleasesRetry = time.Hour
	k3sCatchUpRetry  = 24 * time.Hour
	// One refused as it started, by a build for instance, has moved nothing.
	k3sRefusedRetry = 10 * time.Minute
)

// k3sListChanged says the releases were read since the keeper did, and offer
// another one than it reported.
var k3sListChanged atomic.Bool

// k3sInstalled is whether this machine runs the cluster's server.
var k3sInstalled = func() bool { return fileExists("/var/lib/rancher/k3s/server/node-token") }

// k3sKeeper is the host agent's part: it reports where k3s stands, takes a
// patch at night when that is on, and brings back in line the machines that
// missed an upgrade.
type k3sKeeper struct {
	lookedAt time.Time
	list     []k3s.Release
	listErr  error
	listAt   time.Time
	night    string // the last night an upgrade was started by itself
	blocked  string // what kept the patch from starting the last time
	// toldBlocked is the same, reported once that night's hour is over.
	toldBlocked string
	// tried is the last attempt to bring each machine to a release, by
	// "<machine> <release>".
	tried map[string]catchUpTry
	err   error // of the last look
}

type catchUpTry struct {
	at time.Time
	// ended is when the last run had ended by then: the same one still, and
	// this attempt never ran.
	ended string
}

// check looks once a minute, and answers what it last found until then.
func (k *k3sKeeper) check(now time.Time) error {
	if !k3sInstalled() || now.Sub(k.lookedAt) < k3sReportEvery && !k3sListChanged.Load() {
		return k.err
	}
	k.err = k.look(now)
	return k.err
}

func (k *k3sKeeper) look(now time.Time) error {
	run, err := readK3sRun()
	if err != nil || run != nil && run.State == k3s.Running {
		return err
	}
	k.lookedAt = now
	every := k3sReleasesEvery
	if k.listErr != nil {
		every = k3sReleasesRetry
	}
	if k3sListChanged.Swap(false) || now.Sub(k.listAt) >= every {
		k.listAt = now
		// A list that cannot be read offers nothing, rather than an old one.
		k.list, k.listErr = k3sReleases("")
	}
	nodes, err := k3sCluster().Nodes()
	if err != nil {
		return nil // k3s is restarting, or down: other reports say so
	}
	server, ok := k3s.Server(nodes)
	if !ok {
		return nil
	}
	current := server.Version

	report := hostagent.K3sReport{CheckedAt: now.UTC(), Current: current, Settings: readK3sSettings(), UpdaterOff: !k3sAllowed()}
	for _, n := range nodes {
		report.Machines = append(report.Machines, hostagent.K3sMachine{Name: n.Name, Server: n.Server, Version: n.Version, Online: n.Ready})
	}
	slices.SortFunc(report.Machines, func(a, b hostagent.K3sMachine) int {
		if a.Server != b.Server {
			if a.Server {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	if k.listErr != nil {
		report.Error = clipLine(k.listErr.Error())
	}
	if next := k3s.Next(k.list, current, false, Version); next != nil {
		report.Next = next.K3s
		if k3s.OlderMeshploy(Version, next.MinMeshploy) {
			report.NeedsMeshploy = next.MinMeshploy
		}
	}
	report.TooOldFor = k3s.OutOfReach(k.list, current)
	var stray string
	if run != nil {
		report.Reboot = k3s.NeedsReboot(*run, nodes)
		for _, n := range nodes {
			missed := slices.Contains(run.Skipped, n.Name) && k3s.Compare(n.Version, current) < 0
			ahead := slices.Contains(run.Moved, n.Name) && k3s.Compare(n.Version, current) > 0
			if missed {
				report.Behind = append(report.Behind, n.Name)
			}
			last, wait := k.tried[n.Name+" "+current], k3sCatchUpRetry
			if last.ended == run.FinishedAt {
				wait = k3sRefusedRetry
			}
			// Not towards a server that may still go back.
			if (missed && !notAllBack(run) || ahead) && n.Ready && now.Sub(last.at) >= wait {
				stray = n.Name
			}
		}
	}
	patch := k3s.Next(k.list, current, true, Version)
	local := now.Local()
	if !report.Settings.Auto || patch == nil {
		k.blocked = ""
	}
	if local.Hour() != report.Settings.Hour || k.blocked == "" {
		k.toldBlocked = k.blocked
	}
	report.NightBlocked = k.toldBlocked
	if err := writeHostJSON(filepath.Join(hostagent.StateDir(hostDir), hostagent.K3sFile), report); err != nil {
		return err
	}

	if report.UpdaterOff {
		return nil
	}
	if running, err := upgradeRunning(); err != nil || running {
		return err
	}
	if stray != "" && k.listErr == nil && k3sAPIBlocks() == "" && k3sBusy() == "" {
		if err := launchK3s("--catch-up", stray); err != nil {
			return err
		}
		if k.tried == nil {
			k.tried = map[string]catchUpTry{}
		}
		k.tried[stray+" "+current] = catchUpTry{now, run.FinishedAt}
		return nil
	}
	if !report.Settings.Auto || patch == nil || local.Hour() != report.Settings.Hour || k.night == local.Format(time.DateOnly) {
		return nil
	}
	// One that failed here waits for a person.
	if run != nil && run.State == k3s.Failed && run.To == patch.K3s || notAllBack(run) {
		return nil
	}
	// Asked again until the hour ends: what blocks it may be over by then.
	if k.blocked = strings.Join(k3sBlockers(*patch), " "); k.blocked != "" {
		return nil
	}
	if err := launchK3s("--patch", "--requested-by", "schedule"); err != nil {
		return err
	}
	k.night = local.Format(time.DateOnly)
	return nil
}

// k3sAllowed is the switch only root holds: with the updater off, nothing the
// API writes, the settings included, starts an upgrade.
func k3sAllowed() bool {
	return fileExists(filepath.Join(upgradeStateDir(), upgradeEnabledFile))
}

func readK3sSettings() hostagent.K3sSettings {
	settings := hostagent.DefaultK3sSettings
	if b, err := os.ReadFile(filepath.Join(hostagent.MigrateDir(hostDir), hostagent.K3sSettingsFile)); err == nil {
		_ = json.Unmarshal(b, &settings)
	}
	return settings
}

// launchRequestedK3s starts the upgrade the console asked for, once every
// check passes: what blocks it is then the request's own answer.
func launchRequestedK3s(req hostagent.Request) ([]byte, error) {
	if !k3sInstalled() {
		return nil, errNotTheServer
	}
	if !k3sAllowed() {
		return nil, errors.New("the updater is off on this server: turn it on with sudo meshploy updater start")
	}
	if err := noK3sUpgrade(); err != nil {
		return nil, err
	}
	if running, err := upgradeRunning(); err != nil {
		return nil, err
	} else if running {
		return nil, errAnotherUpgrade
	}
	if err := noK3sLeftBehind(); err != nil {
		return nil, err
	}
	list, err := k3sReleases("")
	if err != nil {
		return nil, err
	}
	next := k3s.Next(list, k3sRelease(), false, Version)
	if err := checkAskedRelease(next, req.Args["release"]); err != nil {
		k3sListChanged.Store(true)
		return nil, err
	}
	if next == nil {
		return nil, errors.New("no newer validated k3s release")
	}
	if why := k3sBlockers(*next); len(why) > 0 {
		return nil, errors.New(strings.Join(why, " "))
	}
	if err := launchK3s("--to", next.K3s, "--requested-by", clip(req.RequestedBy), "--request", req.ID); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"to": next.K3s})
}

func launchK3s(args ...string) error {
	out, err := hostSystemdRun(append([]string{
		"--unit=" + strings.TrimSuffix(k3sUpgradeUnit, ".service"), "--collect", "--no-block", "--service-type=oneshot",
		"--description=Upgrade the cluster's k3s", "--setenv=HOME=/root",
		updaterCLIPath, "k3s", "upgrade"}, args...)...)
	if err != nil {
		return fmt.Errorf("start the k3s upgrade: %s", clipLine(cmp.Or(strings.TrimSpace(out), err.Error())))
	}
	return nil
}
