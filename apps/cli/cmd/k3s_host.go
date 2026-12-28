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
)

// k3sInstalled is whether this machine runs the cluster's server.
var k3sInstalled = func() bool { return fileExists("/var/lib/rancher/k3s/server/node-token") }

// k3sKeeper is the host agent's part: it reports where k3s stands, takes a
// patch at night when that is on, and brings back in line the machines that
// missed an upgrade.
type k3sKeeper struct {
	reported time.Time
	list     []k3s.Release
	listErr  error
	listAt   time.Time
	night    string            // the last night an upgrade was started by itself
	tried    map[string]string // the server's release each machine was last brought to
}

func (k *k3sKeeper) check(now time.Time) error {
	if !k3sInstalled() || now.Sub(k.reported) < k3sReportEvery {
		return nil
	}
	run, err := readK3sRun()
	if err != nil || run != nil && run.State == k3s.Running {
		return err
	}
	k.reported = now
	every := k3sReleasesEvery
	if k.listErr != nil {
		every = k3sReleasesRetry
	}
	if now.Sub(k.listAt) >= every {
		k.listAt = now
		// A list that cannot be read offers nothing, rather than an old one.
		k.list, k.listErr = k3sReleases("")
	}
	nodes, err := k3sCluster().Nodes()
	if err != nil {
		return nil // k3s is restarting, or down: other reports say so
	}
	server := slices.IndexFunc(nodes, func(n k3s.Node) bool { return n.Server })
	if server < 0 {
		return nil
	}
	current := nodes[server].Version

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
	if next := k3s.Next(k.list, current, false); next != nil {
		report.Next, report.Patch = next.K3s, k3s.SameMinor(current, next.K3s)
		if k3s.OlderMeshploy(Version, next.MinMeshploy) {
			report.NeedsMeshploy = next.MinMeshploy
		}
	}
	var stray string
	if run != nil {
		report.Reboot = k3s.NeedsReboot(*run, nodes)
		for _, n := range nodes {
			missed := slices.Contains(run.Skipped, n.Name) && k3s.Compare(n.Version, current) < 0
			ahead := slices.Contains(run.Moved, n.Name) && k3s.Compare(n.Version, current) > 0
			if missed {
				report.Behind = append(report.Behind, n.Name)
			}
			if (missed || ahead) && n.Ready && k.tried[n.Name] != current {
				stray = n.Name
			}
		}
	}
	if err := writeHostJSON(filepath.Join(hostagent.StateDir(hostDir), hostagent.K3sFile), report); err != nil {
		return err
	}

	if stray != "" && k.listErr == nil {
		if k.tried == nil {
			k.tried = map[string]string{}
		}
		k.tried[stray] = current
		return launchK3s("--catch-up", stray)
	}
	patch := k3s.Next(k.list, current, true)
	local := now.Local()
	if !report.Settings.Auto || !k3sAllowed() || patch == nil || local.Hour() != report.Settings.Hour || k.night == local.Format(time.DateOnly) {
		return nil
	}
	// One that failed here waits for a person.
	if run != nil && run.State == k3s.Failed && run.To == patch.K3s {
		return nil
	}
	k.night = local.Format(time.DateOnly)
	return launchK3s("--patch", "--requested-by", "schedule")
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
		return nil, errors.New("this machine does not run the cluster's server")
	}
	if !k3sAllowed() {
		return nil, errors.New("the updater is off on this server: turn it on with sudo meshploy updater start")
	}
	if err := noK3sUpgrade(); err != nil {
		return nil, err
	}
	list, err := k3sReleases("")
	if err != nil {
		return nil, err
	}
	next := k3s.Next(list, k3sRelease(), false)
	if next == nil {
		return nil, errors.New("no newer validated k3s release")
	}
	if why := k3sBlockers(*next); len(why) > 0 {
		return nil, errors.New(strings.Join(why, " "))
	}
	if err := launchK3s("--requested-by", clip(req.RequestedBy)); err != nil {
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
