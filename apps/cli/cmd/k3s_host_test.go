package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meshploy/apps/cli/internal/k3s"
	"github.com/meshploy/packages/hostagent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nodesOnly struct {
	k3s.Cluster
	nodes []k3s.Node
}

func (c nodesOnly) Nodes() ([]k3s.Node, error) { return c.nodes, nil }

// keeperFixture is a server on v1.37.3 with v1.37.4 and v1.38.1 validated. It
// returns what the host agent starts.
func keeperFixture(t *testing.T, st *k3s.State, workers ...k3s.Node) *[]string {
	t.Helper()
	k3sFixture(t, st)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"k3s":"v1.37.3+k3s1"},{"k3s":"v1.37.4+k3s1"},{"k3s":"v1.38.1+k3s1","min_meshploy":"99.0.0"}]`))
	}))
	origURL, origInstalled, origRun, origBlockers, origRelease := k3sReleasesURL, k3sInstalled, hostSystemdRun, k3sBlockers, k3sRelease
	t.Cleanup(func() {
		srv.Close()
		k3sReleasesURL, k3sInstalled, hostSystemdRun, k3sBlockers, k3sRelease = origURL, origInstalled, origRun, origBlockers, origRelease
	})
	k3sReleasesURL = srv.URL
	k3sInstalled = func() bool { return true }
	k3sRelease = func() string { return "v1.37.3+k3s1" }
	k3sBlockers = func(k3s.Release) []string { return nil }
	nodes := append([]k3s.Node{{Name: "gateway", Server: true, Ready: true, Version: "v1.37.3+k3s1", BootID: "1"}}, workers...)
	k3sCluster = func() k3s.Cluster { return nodesOnly{nodes: nodes} }
	started := &[]string{}
	hostSystemdRun = func(args ...string) (string, error) {
		_, cmd, _ := strings.Cut(strings.Join(args, " "), "k3s upgrade ")
		*started = append(*started, cmd)
		return "", nil
	}
	return started
}

func setK3sSettings(t *testing.T, args map[string]string) error {
	t.Helper()
	file, body, perm, err := hostRunRequest(hostagent.Request{Type: hostagent.RequestClusterSettings, Args: args})
	if err != nil {
		return err
	}
	require.NoError(t, os.MkdirAll(hostagent.MigrateDir(hostDir), 0o755))
	return os.WriteFile(filepath.Join(hostagent.MigrateDir(hostDir), file), body, perm)
}

func TestKeeperReportsWhereK3sStands(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded, Skipped: []string{"off"}, Reboot: map[string]string{"gateway": "1"}},
		k3s.Node{Name: "off", Version: "v1.36.8+k3s1"}, k3s.Node{Name: "a-worker", Version: "v1.37.3+k3s1", Ready: true})
	require.NoError(t, new(k3sKeeper).check(time.Now()))
	report, _, err := hostagent.ReadK3s(hostagent.Local(hostDir))
	require.NoError(t, err)
	assert.Equal(t, "v1.37.3+k3s1", report.Current)
	assert.Equal(t, "v1.38.1+k3s1", report.Next)
	assert.False(t, report.Patch)
	assert.Equal(t, "99.0.0", report.NeedsMeshploy)
	assert.Equal(t, []string{"gateway"}, report.Reboot)
	assert.Equal(t, []string{"off"}, report.Behind)
	assert.Equal(t, []hostagent.K3sMachine{
		{Name: "gateway", Server: true, Version: "v1.37.3+k3s1", Online: true},
		{Name: "a-worker", Version: "v1.37.3+k3s1", Online: true},
		{Name: "off", Version: "v1.36.8+k3s1"},
	}, report.Machines)
	assert.True(t, report.UpdaterOff)
	assert.Equal(t, hostagent.K3sSettings{Hour: 3}, report.Settings, "off until someone turns it on")
}

func TestKeeperTakesAPatchAtNightOnce(t *testing.T) {
	night := time.Date(2026, 12, 29, 2, 0, 0, 0, time.Local)
	started := keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	var k k3sKeeper
	require.NoError(t, k.check(night))
	assert.Empty(t, *started, "off by default")

	require.Error(t, setK3sSettings(t, map[string]string{"auto": "true", "hour": "24"}))
	require.NoError(t, setK3sSettings(t, map[string]string{"auto": "true", "hour": "2"}))
	require.NoError(t, k.check(night.Add(-time.Hour)))
	assert.Empty(t, *started, "not the hour")
	require.NoError(t, k.check(night))
	assert.Empty(t, *started, "the updater is off")
	require.NoError(t, os.MkdirAll(upgradeStateDir(), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(upgradeStateDir(), upgradeEnabledFile), nil, 0o644))
	require.NoError(t, k.check(night.Add(2*time.Minute)))
	require.NoError(t, k.check(night.Add(4*time.Minute)))
	assert.Equal(t, []string{"--patch --requested-by schedule"}, *started, "once a night, never another minor")

	b, _ := json.Marshal(k3s.State{State: k3s.Failed, To: "v1.37.4+k3s1"})
	require.NoError(t, os.WriteFile(k3sRunPath(), b, 0o644))
	require.NoError(t, k.check(night.Add(24*time.Hour)))
	assert.Len(t, *started, 1, "a release that failed here waits for a person")
}

func TestKeeperBringsBackAMachineThatWasOff(t *testing.T) {
	started := keeperFixture(t, &k3s.State{State: k3s.Succeeded, Skipped: []string{"late"}},
		k3s.Node{Name: "late", Ready: true, Version: "v1.36.8+k3s1"},
		k3s.Node{Name: "older-on-purpose", Ready: true, Version: "v1.36.8+k3s1"})
	var k k3sKeeper
	require.NoError(t, k.check(time.Now()))
	require.NoError(t, k.check(time.Now().Add(time.Hour)))
	assert.Equal(t, []string{"--catch-up late"}, *started, "once, and only one an upgrade left behind")
}

func TestARequestedUpgradeSaysWhatBlocksIt(t *testing.T) {
	started := keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	req := hostagent.Request{Type: hostagent.RequestClusterUpgrade, RequestedBy: "ada"}
	_, _, _, err := hostRunRequest(req)
	assert.ErrorContains(t, err, "updater is off")
	require.NoError(t, os.MkdirAll(upgradeStateDir(), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(upgradeStateDir(), upgradeEnabledFile), nil, 0o644))
	k3sBlockers = func(k3s.Release) []string { return []string{"The server is not ready."} }
	_, _, _, err = hostRunRequest(req)
	assert.ErrorContains(t, err, "The server is not ready.")
	assert.Empty(t, *started)

	k3sBlockers = func(k3s.Release) []string { return nil }
	_, _, _, err = hostRunRequest(req)
	require.NoError(t, err)
	assert.Equal(t, []string{"--requested-by ada"}, *started)
}
