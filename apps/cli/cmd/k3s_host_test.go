package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
	origURL, origInstalled, origRun, origBlockers, origBusy, origRelease := k3sReleasesURL, k3sInstalled, hostSystemdRun, k3sBlockers, k3sBusy, k3sRelease
	t.Cleanup(func() {
		srv.Close()
		k3sReleasesURL, k3sInstalled, hostSystemdRun, k3sBlockers, k3sBusy, k3sRelease = origURL, origInstalled, origRun, origBlockers, origBusy, origRelease
	})
	k3sReleasesURL = srv.URL
	k3sInstalled = func() bool { return true }
	k3sRelease = func() string { return "v1.37.3+k3s1" }
	k3sBlockers = func(k3s.Release) []string { return nil }
	k3sBusy = func() string { return "" }
	nodes := append([]k3s.Node{{Name: "gateway", Server: true, Ready: true, Version: "v1.37.3+k3s1", BootID: "1"}}, workers...)
	k3sCluster = func() k3s.Cluster { return nodesOnly{nodes: nodes} }
	started := &[]string{}
	hostSystemdRun = func(args ...string) (string, error) {
		how, cmd, _ := strings.Cut(strings.Join(args, " "), updaterCLIPath+" k3s upgrade ")
		assert.Contains(t, how, "--unit=meshploy-k3s-upgrade --collect --no-block", "it outlives the host agent")
		*started = append(*started, cmd)
		return "", nil
	}
	return started
}

func updaterOn(t *testing.T) {
	t.Helper()
	require.NoError(t, os.MkdirAll(upgradeStateDir(), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(upgradeStateDir(), upgradeEnabledFile), nil, 0o644))
}

func readK3sReport(t *testing.T) *hostagent.K3sReport {
	t.Helper()
	report, _, err := hostagent.ReadK3s(hostagent.Local(hostDir))
	require.NoError(t, err)
	return report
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
	report := readK3sReport(t)
	assert.Equal(t, "v1.37.3+k3s1", report.Current)
	assert.Equal(t, "v1.37.4+k3s1", report.Next, "the other minor needs a newer Meshploy")
	assert.Empty(t, report.NeedsMeshploy)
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

func TestKeeperTakesAPatchAtNight(t *testing.T) {
	night := time.Date(2026, 12, 29, 2, 0, 0, 0, time.Local)
	started := keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	// Each on its own: a keeper looks once a minute.
	check := func(at time.Time) { t.Helper(); require.NoError(t, new(k3sKeeper).check(at)) }
	require.NoError(t, setK3sSettings(t, map[string]string{"auto": "true", "hour": "2"}))
	check(night)
	assert.Empty(t, *started, "the updater is off")
	updaterOn(t)
	check(night.Add(-time.Hour))
	assert.Empty(t, *started, "not the hour")
	require.Error(t, setK3sSettings(t, map[string]string{"auto": "true", "hour": "24"}))
	require.NoError(t, setK3sSettings(t, map[string]string{"auto": "false", "hour": "2"}))
	check(night)
	assert.Empty(t, *started, "off, as it is until someone turns it on")

	require.NoError(t, setK3sSettings(t, map[string]string{"auto": "true", "hour": "2"}))
	var k k3sKeeper
	require.NoError(t, k.check(night))
	assert.Equal(t, []string{"--patch --requested-by schedule"}, *started, "never another minor")
	require.NoError(t, k.check(night.Add(2*time.Minute)))
	assert.Len(t, *started, 2, "a backup that began meanwhile had it refused: tried again")
	require.NoError(t, k.check(night.Add(time.Hour)))
	assert.Len(t, *started, 2, "until the hour ends")

	b, _ := json.Marshal(k3s.State{State: k3s.Failed, To: "v1.37.4+k3s1"})
	require.NoError(t, os.WriteFile(k3sRunPath(), b, 0o644))
	require.NoError(t, k.check(night.Add(24*time.Hour)))
	assert.Len(t, *started, 2, "a release that failed here waits for a person")
}

func TestKeeperSaysWhatKeptThePatchFromStarting(t *testing.T) {
	night := time.Date(2026, 12, 29, 3, 0, 0, 0, time.Local)
	started := keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	updaterOn(t)
	require.NoError(t, setK3sSettings(t, map[string]string{"auto": "true", "hour": "3"}))
	k3sBlockers = func(k3s.Release) []string { return []string{"Not enough disk."} }
	var k k3sKeeper
	require.NoError(t, k.check(night))
	require.NoError(t, k.check(night.Add(2*time.Minute)))
	assert.Empty(t, readK3sReport(t).NightBlocked, "it may still start before the hour ends")
	require.NoError(t, k.check(night.Add(5*time.Hour)))
	assert.Empty(t, *started)
	assert.Equal(t, "Not enough disk.", readK3sReport(t).NightBlocked, "still said in the morning")
	require.NoError(t, k.check(night.Add(24*time.Hour)))
	require.NoError(t, k.check(night.Add(24*time.Hour+2*time.Minute)))
	assert.Equal(t, "Not enough disk.", readK3sReport(t).NightBlocked, "and until a night it starts")

	k3sBlockers = func(k3s.Release) []string { return nil }
	require.NoError(t, k.check(night.Add(48*time.Hour)))
	require.NoError(t, k.check(night.Add(49*time.Hour)))
	assert.Len(t, *started, 1)
	assert.Empty(t, readK3sReport(t).NightBlocked)
}

func TestKeeperBringsBackAMachineThatWasOff(t *testing.T) {
	started := keeperFixture(t, &k3s.State{State: k3s.Succeeded, Skipped: []string{"late"}},
		k3s.Node{Name: "late", Ready: true, Version: "v1.36.8+k3s1"},
		k3s.Node{Name: "older-on-purpose", Ready: true, Version: "v1.36.8+k3s1"})
	var k k3sKeeper
	now := time.Now()
	check := func(after time.Duration) error { return k.check(now.Add(after)) }
	require.NoError(t, check(0))
	assert.Empty(t, *started, "the updater is off")
	updaterOn(t)
	k3sBusy = func() string { return "Under way: a build." }
	require.NoError(t, check(2*time.Minute))
	k3sBusy = func() string { return "" }
	unlock, _, err := lockUpgrade(filepath.Join(upgradeDir, "lock"))
	require.NoError(t, err)
	require.NoError(t, check(4*time.Minute))
	unlock()
	assert.Empty(t, *started, "it waits for a build, and for an upgrade")

	run := hostSystemdRun
	hostSystemdRun = func(...string) (string, error) { return "unit exists", errors.New("exit status 1") }
	require.Error(t, check(6*time.Minute))
	hostSystemdRun = run
	require.NoError(t, check(8*time.Minute))
	require.NoError(t, check(10*time.Minute))
	assert.Equal(t, []string{"--catch-up late"}, *started, "only one an upgrade left behind, and once it did start")
	require.NoError(t, check(25*time.Hour))
	assert.Len(t, *started, 2, "again the next day when it is still behind")

	// It ran, that is what the day is for; one refused as it started is sooner.
	require.NoError(t, check(25*time.Hour+30*time.Minute))
	assert.Len(t, *started, 3)
	require.NoError(t, writeHostJSON(k3sRunPath(), k3s.State{State: k3s.Succeeded, Skipped: []string{"late"}, FinishedAt: "2026-12-30T10:00:00Z"}))
	require.NoError(t, check(27*time.Hour))
	assert.Len(t, *started, 3)
}

func TestARequestedUpgradeSaysWhatBlocksIt(t *testing.T) {
	started := keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	ask := func(release string) error {
		_, _, _, err := hostRunRequest(hostagent.Request{ID: "7b0c", Type: hostagent.RequestClusterUpgrade, RequestedBy: "ada", Args: map[string]string{"release": release}})
		return err
	}
	assert.ErrorContains(t, ask("v1.37.4+k3s1"), "updater is off")
	updaterOn(t)
	assert.ErrorContains(t, ask("v1.38.1+k3s1"), "no longer the release")
	k3sBlockers = func(k3s.Release) []string { return []string{"The server is not ready."} }
	assert.ErrorContains(t, ask("v1.37.4+k3s1"), "The server is not ready.")
	k3sBlockers = func(k3s.Release) []string { return nil }
	unlock, _, err := lockUpgrade(filepath.Join(upgradeDir, "lock"))
	require.NoError(t, err)
	assert.ErrorIs(t, ask("v1.37.4+k3s1"), errAnotherUpgrade)
	unlock()
	assert.Empty(t, *started)

	require.NoError(t, ask("v1.37.4+k3s1"))
	assert.Equal(t, []string{"--to v1.37.4+k3s1 --requested-by ada --request 7b0c"}, *started)

	require.NoError(t, writeHostJSON(k3sRunPath(), k3s.State{State: k3s.Failed}))
	assert.ErrorIs(t, ask("v1.37.4+k3s1"), errNotBack)
}

func TestTheHostAgentTakesBackAnUpgradeCutShort(t *testing.T) {
	fakeHost(t, nil, nil)
	c := k3sFixture(t, &k3s.State{State: k3s.Running, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- hostServe(ctx, io.Discard) }()
	assert.Eventually(t, func() bool {
		st, err := readK3sRun()
		return err == nil && st.State == k3s.Failed && st.RolledBack
	}, 5*time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	assert.Equal(t, "v1.37.3+k3s1", c.version)
}

func TestWhatIsOfferedFollowsAListThatChanged(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	updaterOn(t)
	list := `[{"k3s":"v1.37.3+k3s1"},{"k3s":"v1.37.4+k3s1"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, list) }))
	defer srv.Close()
	k3sReleasesURL = srv.URL
	var k k3sKeeper
	now := time.Now()
	require.NoError(t, k.check(now))
	list = `[{"k3s":"v1.37.3+k3s1"},{"k3s":"v1.37.5+k3s1"}]`
	_, _, _, err := hostRunRequest(hostagent.Request{Type: hostagent.RequestClusterUpgrade, Args: map[string]string{"release": "v1.37.4+k3s1"}})
	require.ErrorContains(t, err, "no longer the release")
	require.NoError(t, k.check(now.Add(time.Second)))
	assert.Equal(t, "v1.37.5+k3s1", readK3sReport(t).Next)
}

func TestAKeeperThatCannotWriteSaysItOnce(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	require.NoError(t, os.MkdirAll(filepath.Join(hostagent.StateDir(hostDir), hostagent.K3sFile, "full"), 0o755))
	var out strings.Builder
	tell := sayOnce(&out, "k3s: ")
	var k k3sKeeper
	now := time.Now()
	for i := range 20 {
		tell(k.check(now.Add(time.Duration(i) * recoverInterval)))
	}
	assert.Equal(t, 1, strings.Count(out.String(), "k3s: "), out.String())
}

// The upgrade can be refused before the host agent has written that it started it.
func TestARefusalIsNotWrittenOver(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	updaterOn(t)
	const id = "7b0c5c1e-8d55-4d0f-9d5e-0a4f4f7f3c11"
	hostSystemdRun = func(...string) (string, error) {
		k3sBlockers = func(k3s.Release) []string { return []string{"Under way: a backup."} }
		assert.Error(t, k3sUpgradeAsked(io.Discard, k3sOptions{request: id}))
		return "", nil
	}
	runHostRequest(hostagent.Request{ID: id, Type: hostagent.RequestClusterUpgrade, Args: map[string]string{"release": "v1.37.4+k3s1"}})
	st, err := hostagent.ReadRequestStatus(hostagent.Local(hostDir), id)
	require.NoError(t, err)
	assert.Equal(t, hostagent.RequestFailed, st.State)
	assert.Contains(t, st.Error, "a backup")
	assert.NotNil(t, st.FinishedAt)
}

func TestNoPatchAtNightWhileAnUpgradeIsNotAllBack(t *testing.T) {
	night := time.Date(2026, 12, 29, 3, 0, 0, 0, time.Local)
	st := &k3s.State{State: k3s.Failed, To: "v1.36.8+k3s1"}
	started := keeperFixture(t, st)
	updaterOn(t)
	require.NoError(t, setK3sSettings(t, map[string]string{"auto": "true", "hour": "3"}))
	require.NoError(t, new(k3sKeeper).check(night))
	assert.Empty(t, *started)
	st.RolledBack = true
	require.NoError(t, writeHostJSON(k3sRunPath(), st))
	require.NoError(t, new(k3sKeeper).check(night))
	assert.Len(t, *started, 1, "another release than the one that failed")
}
