package cmd

import (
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

// oneServer is a cluster of one machine, on the release version says.
type oneServer struct {
	k3s.Cluster
	version string
}

func (c *oneServer) Nodes() ([]k3s.Node, error) {
	return []k3s.Node{{Name: "gateway", Server: true, Ready: true, Version: c.version}}, nil
}
func (c *oneServer) RevertServer(from string, _ bool) error { c.version = from; return nil }
func (c *oneServer) Apps() (map[string]int, error)          { return nil, nil }
func (c *oneServer) Probe() error                           { return nil }
func (c *oneServer) SwapServer(r k3s.Release) (bool, error) { c.version = r.K3s; return false, nil }

func k3sFixture(t *testing.T, st *k3s.State) *oneServer {
	t.Helper()
	origDir, origUpgrade, origCluster, origTries := hostDir, upgradeDir, k3sCluster, k3sTries
	t.Cleanup(func() { hostDir, upgradeDir, k3sCluster, k3sTries = origDir, origUpgrade, origCluster, origTries })
	origHeld := k3sHeldAfter
	t.Cleanup(func() { k3sHeldAfter = origHeld })
	hostDir, upgradeDir, k3sTries, k3sHeldAfter = t.TempDir(), t.TempDir(), 1, 0
	c := &oneServer{version: "v1.37.4+k3s1"}
	k3sCluster = func() k3s.Cluster { return c }
	require.NoError(t, os.MkdirAll(hostagent.StateDir(hostDir), 0o755))
	require.NoError(t, writeHostJSON(k3sRunPath(), st))
	return c
}

func TestAnInterruptedK3sUpgradeIsTakenBack(t *testing.T) {
	c := k3sFixture(t, &k3s.State{State: k3s.Running, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true})

	unlock, _, err := lockUpgrade(filepath.Join(upgradeDir, "lock"))
	require.NoError(t, err)
	found, err := takeBackInterrupted(io.Discard)
	require.NoError(t, err)
	assert.False(t, found, "the run still holds the lock: it is alive")
	unlock()

	found, err = takeBackInterrupted(io.Discard)
	assert.True(t, found)
	assert.Error(t, err)
	assert.Equal(t, "v1.37.3+k3s1", c.version)
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.Equal(t, k3s.Failed, st.State)
	assert.True(t, st.RolledBack)
	assert.NotEmpty(t, st.FinishedAt)

	found, err = takeBackInterrupted(io.Discard)
	assert.False(t, found, "once")
	assert.NoError(t, err)
}

func TestAServerUpgradeWaitsForK3sToGoBack(t *testing.T) {
	k3sFixture(t, &k3s.State{State: k3s.Running, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1"})
	// --no-sync, so that it does not stop at not being root first.
	require.NoError(t, serverUpgradeCmd.Flags().Set("no-sync", "true"))
	t.Cleanup(func() { _ = serverUpgradeCmd.Flags().Set("no-sync", "false") })
	assert.ErrorContains(t, runServerUpgrade(serverUpgradeCmd, nil), "k3s upgrade is running")
}

func TestAnotherReleaseThanTheOneAskedForIsRefused(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	assert.ErrorContains(t, k3sUpgrade(io.Discard, k3sOptions{to: "v1.37.9+k3s1"}), "no longer the release")
}

// lateMachine is a cluster with one machine on version, that records what is
// done to it.
type lateMachine struct {
	oneServer
	late k3s.Node
	did  []string
	held bool
}

func (c *lateMachine) Nodes() ([]k3s.Node, error) {
	server, err := c.oneServer.Nodes()
	return append(server, c.late), err
}

// live notes whether the API knows, while a machine moves, that one does.
func (c *lateMachine) live() {
	st, err := readK3sRun()
	c.held = err == nil && st.Live(time.Now())
}
func (c *lateMachine) KeepNode(string) error { return nil }
func (c *lateMachine) SwapNode(name string, r k3s.Release) (bool, error) {
	c.live()
	c.did = append(c.did, name+" to "+r.K3s)
	c.late.Version = r.K3s
	return false, nil
}
func (c *lateMachine) RevertNode(name, to string) error {
	c.live()
	c.did = append(c.did, name+" back to "+to)
	c.late.Version = to
	return nil
}

func TestCatchUpBringsOneMachineToTheServersRelease(t *testing.T) {
	keeperFixture(t, &k3s.State{ID: "1", State: k3s.Succeeded, Skipped: []string{"late"}})
	c := &lateMachine{oneServer: oneServer{version: "v1.37.4+k3s1"}, late: k3s.Node{Name: "late", Ready: true, Version: "v1.36.8+k3s1"}}
	k3sCluster = func() k3s.Cluster { return c }
	catchUp := func(name string) error { return k3sUpgrade(io.Discard, k3sOptions{catchUp: name}) }

	assert.ErrorContains(t, catchUp("gateway"), "no machine named gateway")
	k3sBusy = func() string { return "Under way: a backup or a restore. Wait for it to finish." }
	assert.ErrorContains(t, catchUp("late"), "a backup")
	assert.Empty(t, c.did)

	k3sBusy = func() string { return "" }
	require.NoError(t, catchUp("late"))
	assert.True(t, c.held, "changes and backups wait meanwhile")
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.Empty(t, st.Skipped)
	assert.Equal(t, k3s.Succeeded, st.State)
	require.NoError(t, catchUp("late"))
	assert.Equal(t, []string{"late to v1.37.4+k3s1"}, c.did, "nothing left to do the second time")

	// One that went off before it could be taken back with the others.
	c.did, c.version, c.held = nil, "v1.37.3+k3s1", false
	require.NoError(t, catchUp("late"))
	assert.True(t, c.held)
	assert.Equal(t, []string{"late back to v1.37.3+k3s1"}, c.did)
}

func TestAFinishedK3sUpgradeIsLeftAlone(t *testing.T) {
	c := k3sFixture(t, &k3s.State{State: k3s.Succeeded, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true})
	found, err := takeBackInterrupted(io.Discard)
	require.NoError(t, err)
	assert.False(t, found)
	assert.Equal(t, "v1.37.4+k3s1", c.version)
}

func TestAnUpgradeWaitsForAnInterruptedOneToGoBack(t *testing.T) {
	k3sFixture(t, &k3s.State{State: k3s.Running, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true})
	err := k3sUpgrade(io.Discard, k3sOptions{})
	assert.ErrorContains(t, err, "interrupted")
	assert.ErrorContains(t, err, "meshploy k3s rollback", "the way out without a host agent")
}

func TestTheNextUpgradeKeepsARestartStillDue(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded, Skipped: []string{"late"}, Reboot: map[string]string{"late": "1", "gateway": "0"}})
	c := &lateMachine{oneServer: oneServer{version: "v1.37.3+k3s1"}, late: k3s.Node{Name: "late", BootID: "1", Version: "v1.37.3+k3s1"}}
	k3sCluster = func() k3s.Cluster { return c }
	require.NoError(t, k3sUpgrade(io.Discard, k3sOptions{}))
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.Equal(t, "v1.37.4+k3s1", st.To)
	assert.Equal(t, []string{"late"}, st.Skipped)
	assert.Equal(t, map[string]string{"late": "1"}, st.Reboot)
}

func TestWhatBlocksAnUpgradeStopsItAndACheckChangesNothing(t *testing.T) {
	keeperFixture(t, &k3s.State{ID: "last", State: k3s.Succeeded})
	c := &oneServer{version: "v1.37.3+k3s1"}
	k3sCluster = func() k3s.Cluster { return c }
	untouched := func() {
		t.Helper()
		assert.Equal(t, "v1.37.3+k3s1", c.version)
		st, err := readK3sRun()
		require.NoError(t, err)
		assert.Equal(t, "last", st.ID)
		assert.Equal(t, k3s.Succeeded, st.State)
	}
	require.NoError(t, k3sUpgrade(io.Discard, k3sOptions{check: true}))
	untouched()
	k3sBlockers = func(k3s.Release) []string { return []string{"Not enough disk."} }
	assert.ErrorContains(t, k3sUpgrade(io.Discard, k3sOptions{}), "Not enough disk.")
	untouched()

	// One that starts after the checks, before the API holds it back.
	k3sBlockers = func(k3s.Release) []string { return nil }
	k3sBusy = func() string {
		st, err := readK3sRun()
		require.NoError(t, err)
		assert.True(t, st.Live(time.Now()), "looked at once the API can know")
		return "Under way: a backup or a restore."
	}
	assert.ErrorContains(t, k3sUpgrade(io.Discard, k3sOptions{}), "a backup")
	untouched()

	k3sInstalled = func() bool { return false }
	assert.ErrorIs(t, k3sUpgrade(io.Discard, k3sOptions{}), errNotTheServer)
}

func TestAnUpgradeOfMeshployAndOneOfK3sNeverOverlap(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	unlock, ok, err := lockUpgrades(serverUpgradeLock)
	require.NoError(t, err)
	require.True(t, ok)
	assert.ErrorIs(t, k3sUpgrade(io.Discard, k3sOptions{}), errAnotherUpgrade)
	unlock()

	unlock, ok, err = lockK3s()
	require.NoError(t, err)
	require.True(t, ok)
	defer unlock()
	require.NoError(t, serverUpgradeCmd.Flags().Set("no-sync", "true"))
	t.Cleanup(func() { _ = serverUpgradeCmd.Flags().Set("no-sync", "false") })
	assert.ErrorIs(t, runServerUpgrade(serverUpgradeCmd, nil), errAnotherUpgrade)
}

func TestARunBeatsAndWarnsOnceWhenItCannotBeWritten(t *testing.T) {
	st := &k3s.State{State: k3s.Running}
	k3sFixture(t, st)
	orig := upgradeHeartbeat
	t.Cleanup(func() { upgradeHeartbeat = orig })
	upgradeHeartbeat = 5 * time.Millisecond
	var out strings.Builder
	require.NoError(t, runK3s(&out, st, func(*k3s.Upgrader) error {
		require.NoError(t, os.Remove(k3sRunPath()))
		require.Eventually(t, func() bool { return fileExists(k3sRunPath()) }, 5*time.Second, 5*time.Millisecond, "written again while it runs")
		// A folder in its place: no write goes through.
		require.Eventually(t, func() bool {
			_ = os.Remove(k3sRunPath())
			return os.MkdirAll(filepath.Join(k3sRunPath(), "full"), 0o755) == nil
		}, 5*time.Second, time.Millisecond)
		time.Sleep(100 * time.Millisecond)
		return nil
	}))
	assert.Equal(t, 1, strings.Count(out.String(), "warning:"), out.String())
}

// stuckServer cannot go back until free.
type stuckServer struct {
	oneServer
	free bool
}

func (c *stuckServer) RevertServer(from string, database bool) error {
	if !c.free {
		return errors.New("no space left on device")
	}
	return c.oneServer.RevertServer(from, database)
}

func TestAWayBackThatFailedIsTakenUpAgainByHand(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Running, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true})
	c := &stuckServer{oneServer: oneServer{version: "v1.37.4+k3s1"}}
	k3sCluster = func() k3s.Cluster { return c }
	assert.ErrorContains(t, k3sRollback(io.Discard), "no space left", "one cut short, with no host agent to take it back")
	assert.ErrorContains(t, k3sRollback(io.Discard), "no space left")
	assert.ErrorIs(t, k3sUpgrade(io.Discard, k3sOptions{}), errNotBack, "another try would forget what is left to take back")
	c.free = true
	require.NoError(t, k3sRollback(io.Discard))
	assert.Equal(t, "v1.37.3+k3s1", c.version)
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.True(t, st.RolledBack)
	assert.Equal(t, k3s.Failed, st.State)
	assert.Equal(t, "the upgrade was interrupted", st.Error)

	c.version = "v1.37.4+k3s1"
	require.NoError(t, k3sRollback(io.Discard))
	assert.Equal(t, "v1.37.4+k3s1", c.version, "once")
}

func TestWhatRunsOnTheHostHoldsAnUpgradeBack(t *testing.T) {
	k3sFixture(t, &k3s.State{State: k3s.Succeeded})
	host := hostagent.Local(hostDir)
	require.NoError(t, os.MkdirAll(hostagent.InboxDir(hostDir), 0o755))
	require.NoError(t, os.MkdirAll(hostagent.RequestsDir(hostDir), 0o755))
	require.NoError(t, writeHostJSON(filepath.Join(hostagent.StateDir(hostDir), hostagent.AgentFile), hostagent.Agent{StartedAt: time.Now().Add(-time.Hour)}))
	assert.Empty(t, workOnHost())

	const id = "7b0c5c1e-8d55-4d0f-9d5e-0a4f4f7f3c11"
	request := func(kind, state string, started time.Time) {
		require.NoError(t, writeHostJSON(filepath.Join(hostagent.RequestsDir(hostDir), id+".json"),
			hostagent.RequestStatus{ID: id, Type: kind, State: state, StartedAt: started}))
	}
	request(hostagent.RequestMigrateMove, hostagent.RequestRunning, time.Now())
	assert.Equal(t, "a Dokploy migration", workOnHost())
	request(hostagent.RequestMigrateMove, hostagent.RequestRunning, time.Now().Add(-2*time.Hour))
	assert.Empty(t, workOnHost(), "it died with the host agent that ran it")
	request(hostagent.RequestMigrateMove, hostagent.RequestSucceeded, time.Now())
	assert.Empty(t, workOnHost())

	// The backup's flag is no request: the host agent leaves it there.
	require.NoError(t, host.Put(hostagent.BackupFile, []byte(`{"running":true}`), false))
	rr := &requestRunner{running: map[string]bool{}}
	rr.check(func(task hostagent.Task) { t.Errorf("reported %+v", task) })
	assert.Equal(t, "a backup or a restore", workOnHost())

	// The other way round, a cleanup waits for the upgrade.
	req := hostagent.Request{ID: id, Type: hostagent.RequestRegistryGC, RequestedAt: time.Now()}
	require.NoError(t, hostagent.QueueRequest(host, req))
	require.NoError(t, writeHostJSON(k3sRunPath(), k3s.State{State: k3s.Running}))
	rr.check(func(task hostagent.Task) { t.Errorf("reported %+v", task) })
	rr.wg.Wait()
	assert.FileExists(t, filepath.Join(hostagent.InboxDir(hostDir), hostagent.RequestFileName(req)))
}

func TestARollbackThatWorkedIsNoError(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Running, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true})
	c := &lateMachine{oneServer: oneServer{version: "v1.37.4+k3s1"}, late: k3s.Node{Name: "late", Ready: true, Version: "v1.37.4+k3s1"}}
	k3sCluster = func() k3s.Cluster { return c }
	require.NoError(t, k3sRollback(io.Discard))
	assert.Equal(t, "v1.37.3+k3s1", c.version)

	st := &k3s.State{State: k3s.Succeeded, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1"}
	k3s.BeginCatchUp(st, "late", "v1.37.3+k3s1")
	require.NoError(t, writeHostJSON(k3sRunPath(), st))
	require.NoError(t, k3sRollback(io.Discard))
	assert.Equal(t, []string{"late back to v1.37.3+k3s1"}, c.did)
	got, err := readK3sRun()
	require.NoError(t, err)
	assert.Equal(t, k3s.Succeeded, got.State)
}

func TestARollbackNeverUndoesAnUpgradeThatWorked(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true})
	c := &oneServer{version: "v1.37.4+k3s1"}
	k3sCluster = func() k3s.Cluster { return c }
	var out strings.Builder
	require.NoError(t, k3sRollback(&out))
	assert.Contains(t, out.String(), "Nothing to take back")
	assert.Equal(t, "v1.37.4+k3s1", c.version)
}

func TestARollbackWaitsForWhatItWouldCut(t *testing.T) {
	keeperFixture(t, &k3s.State{ID: "1", State: k3s.Failed, Error: "no", From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true})
	c := &oneServer{version: "v1.37.4+k3s1"}
	k3sCluster = func() k3s.Cluster { return c }
	k3sBusy = func() string { return "Under way: a backup or a restore." }
	assert.ErrorContains(t, k3sRollback(io.Discard), "a backup")
	unlock, ok, err := lockUpgrades(serverUpgradeLock)
	require.NoError(t, err)
	require.True(t, ok)
	assert.ErrorIs(t, k3sRollback(io.Discard), errAnotherUpgrade)
	unlock()
	k3sInstalled = func() bool { return false }
	assert.ErrorIs(t, k3sRollback(io.Discard), errNotTheServer)
	k3sInstalled = func() bool { return true }
	assert.Equal(t, "v1.37.4+k3s1", c.version)
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.Equal(t, k3s.Failed, st.State, "still to be taken back")

	// A cluster that is down is what a rollback is for.
	k3sBusy = func() string { return k3s.NoAnswer }
	require.NoError(t, k3sRollback(io.Discard))
	assert.Equal(t, "v1.37.3+k3s1", c.version)
}

// lostMachine goes nowhere until it is reached.
type lostMachine struct {
	lateMachine
	reached bool
}

func (c *lostMachine) SwapNode(string, k3s.Release) (bool, error) {
	c.late.Ready = false
	return false, errors.New("no route")
}
func (c *lostMachine) RevertNode(name, to string) error {
	if !c.reached {
		return errors.New("no route")
	}
	c.late.Ready = true
	return c.lateMachine.RevertNode(name, to)
}

func TestAMachineThatDidNotGoBackAfterItsCatchUpIsTakenUpByHand(t *testing.T) {
	keeperFixture(t, &k3s.State{ID: "1", State: k3s.Succeeded, Skipped: []string{"late"}})
	c := &lostMachine{lateMachine: lateMachine{oneServer: oneServer{version: "v1.37.4+k3s1"}, late: k3s.Node{Name: "late", Ready: true, Version: "v1.37.3+k3s1"}}}
	k3sCluster = func() k3s.Cluster { return c }
	require.Error(t, k3sUpgrade(io.Discard, k3sOptions{catchUp: "late"}))
	assert.ErrorContains(t, k3sRollback(io.Discard), "no route")
	c.reached = true
	require.NoError(t, k3sRollback(io.Discard))
	assert.True(t, c.held)
	assert.Equal(t, []string{"late back to v1.37.3+k3s1"}, c.did)
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.Equal(t, k3s.Succeeded, st.State)
	assert.Nil(t, st.CatchUp)
}

func TestARequestThatDidNotStartSaysWhy(t *testing.T) {
	keeperFixture(t, nil)
	require.NoError(t, os.Remove(k3sRunPath()))
	c := &oneServer{version: "v1.37.3+k3s1"}
	k3sCluster = func() k3s.Cluster { return c }
	const id = "7b0c5c1e-8d55-4d0f-9d5e-0a4f4f7f3c11"
	require.NoError(t, os.MkdirAll(hostagent.RequestsDir(hostDir), 0o755))
	require.NoError(t, writeHostJSON(filepath.Join(hostagent.RequestsDir(hostDir), id+".json"),
		hostagent.RequestStatus{ID: id, Type: hostagent.RequestClusterUpgrade, State: hostagent.RequestSucceeded}))
	answer := func() *hostagent.RequestStatus {
		st, err := hostagent.ReadRequestStatus(hostagent.Local(hostDir), id)
		require.NoError(t, err)
		return st
	}
	k3sBusy = func() string { return "Under way: a backup or a restore." }
	require.Error(t, k3sUpgradeAsked(io.Discard, k3sOptions{request: id}))
	assert.NoFileExists(t, k3sRunPath(), "as if it had not been asked")
	assert.Equal(t, hostagent.RequestFailed, answer().State)
	assert.Contains(t, answer().Error, "a backup")

	k3sBusy = func() string { return "" }
	require.NoError(t, writeHostJSON(filepath.Join(hostagent.RequestsDir(hostDir), id+".json"),
		hostagent.RequestStatus{ID: id, Type: hostagent.RequestClusterUpgrade, State: hostagent.RequestSucceeded}))
	k3sCluster = func() k3s.Cluster { return &stuckServer{oneServer: *c} }
	k3sTries = 1
	require.NoError(t, k3sUpgradeAsked(io.Discard, k3sOptions{request: id}))
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.Equal(t, id, st.ID)
	assert.Equal(t, hostagent.RequestSucceeded, answer().State)
}

func TestARestartStillDueSurvivesACutInTheFirstSeconds(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded, Reboot: map[string]string{"gateway": "1"}})
	k3sCluster = func() k3s.Cluster { return &oneServer{version: "v1.37.3+k3s1"} }
	var cut *k3s.State
	k3sBusy = func() string { cut, _ = readK3sRun(); return "" }
	require.NoError(t, k3sUpgrade(io.Discard, k3sOptions{}))
	assert.Equal(t, map[string]string{"gateway": "1"}, cut.RebootBefore)
}

func TestAMigrationAndAnUpgradeOfK3sNeverOverlap(t *testing.T) {
	k3sFixture(t, &k3s.State{State: k3s.Succeeded})
	one, err := keepK3sOut()
	require.NoError(t, err)
	two, err := keepK3sOut()
	require.NoError(t, err, "only an upgrade of k3s is kept out")
	one()
	assert.Equal(t, "a Dokploy migration", workOnHost())
	two()
	assert.Empty(t, workOnHost())

	require.NoError(t, writeHostJSON(k3sRunPath(), k3s.State{State: k3s.Running}))
	_, err = openMigration()
	assert.ErrorContains(t, err, "k3s upgrade is running")
	_, err = runMigratePrepare()
	assert.ErrorContains(t, err, "k3s upgrade is running")
	assert.Empty(t, workOnHost(), "nothing is left held")
}

func TestAnAPIThatHoldsNothingBackIsUpgradedFirst(t *testing.T) {
	origDir, origURL := meshployInstDir, upgradeHealthURL
	t.Cleanup(func() { meshployInstDir, upgradeHealthURL = origDir, origURL })
	meshployInstDir = t.TempDir()
	assert.Empty(t, k3sAPIBlocks(), "no Meshploy here")
	require.NoError(t, os.WriteFile(filepath.Join(meshployInstDir, ".env"), nil, 0o600))
	body := `{"status":"ok"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
	defer srv.Close()
	upgradeHealthURL = srv.URL
	assert.Contains(t, k3sAPIBlocks(), "Update Meshploy first")
	body = `{"status":"ok","holds_for_k3s":true}`
	assert.Empty(t, k3sAPIBlocks())
	srv.Close()
	assert.Contains(t, k3sAPIBlocks(), "does not answer")
}

func TestAServerUpgradeWithoutRootTakesNoLock(t *testing.T) {
	fx := newUpgradeFixture(t)
	k3sFixture(t, &k3s.State{State: k3s.Succeeded})
	require.NoError(t, os.Chmod(upgradeDir, 0o500))
	t.Cleanup(func() { _ = serverUpgradeCmd.Flags().Set("no-sync", "false") })
	require.NoError(t, serverUpgradeCmd.Flags().Set("no-sync", "true"))
	serverUpgradeCmd.SetContext(t.Context())
	require.NoError(t, runServerUpgrade(serverUpgradeCmd, nil))
	assert.NotEmpty(t, fx.compose, "it went on")
}

func TestACheckNeverBringsAMachineBack(t *testing.T) {
	t.Cleanup(func() {
		for flag, unset := range map[string]string{"check": "false", "catch-up": ""} {
			_ = k3sUpgradeCmd.Flags().Set(flag, unset)
			k3sUpgradeCmd.Flags().Lookup(flag).Changed = false
		}
	})
	require.NoError(t, k3sUpgradeCmd.ParseFlags([]string{"--check", "--catch-up", "late"}))
	assert.Error(t, k3sUpgradeCmd.ValidateFlagGroups())
}

// The server is still on the newer release and may go back: a machine brought
// to it would end up newer than its server.
func TestNoMachineCatchesUpWithAServerThatMayGoBack(t *testing.T) {
	st := &k3s.State{State: k3s.Failed, From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", ServerMoved: true, Skipped: []string{"late"}}
	started := keeperFixture(t, st)
	updaterOn(t)
	c := &lateMachine{oneServer: oneServer{version: "v1.37.4+k3s1"}, late: k3s.Node{Name: "late", Ready: true, Version: "v1.37.3+k3s1"}}
	k3sCluster = func() k3s.Cluster { return c }
	assert.ErrorIs(t, k3sUpgrade(io.Discard, k3sOptions{catchUp: "late"}), errNotBack)
	require.NoError(t, new(k3sKeeper).check(time.Now()))
	assert.Empty(t, *started)
	assert.Empty(t, c.did)
	require.NoError(t, k3sRollback(io.Discard))
	assert.Equal(t, "v1.37.3+k3s1", c.version)
	assert.Equal(t, "v1.37.3+k3s1", c.late.Version)

	// One newer than its server is sent back all the same.
	st.Moved = []string{"late"}
	require.NoError(t, writeHostJSON(k3sRunPath(), st))
	c.late.Version = "v1.37.4+k3s1"
	require.NoError(t, new(k3sKeeper).check(time.Now()))
	assert.Equal(t, []string{"--catch-up late"}, *started)
	require.NoError(t, k3sUpgrade(io.Discard, k3sOptions{catchUp: "late"}))
	assert.Equal(t, []string{"late back to v1.37.3+k3s1"}, c.did)
}

func TestAMachineThatIsOffIsNotWaitedFor(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded, Skipped: []string{"late"}})
	c := &lateMachine{oneServer: oneServer{version: "v1.37.4+k3s1"}, late: k3s.Node{Name: "late", Version: "v1.37.3+k3s1"}}
	k3sCluster = func() k3s.Cluster { return c }
	assert.ErrorContains(t, k3sUpgrade(io.Discard, k3sOptions{catchUp: "late"}), "late is off")
	assert.Empty(t, c.did)
}

func TestAServerTooOldForTheListIsSaidSo(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded})
	k3sRelease = func() string { return "v1.35.2+k3s1" }
	assert.ErrorContains(t, k3sUpgrade(io.Discard, k3sOptions{}), "the validated releases start at v1.37.3+k3s1")
	k3sCluster = func() k3s.Cluster { return &oneServer{version: "v1.35.2+k3s1"} }
	require.NoError(t, new(k3sKeeper).check(time.Now()))
	assert.Equal(t, "v1.37.3+k3s1", readK3sReport(t).TooOldFor)
}

func TestTheSandboxAndAnUpgradeOfK3sNeverOverlap(t *testing.T) {
	k3sFixture(t, &k3s.State{State: k3s.Succeeded})
	unlock, err := takeK3s()
	require.NoError(t, err)
	assert.ErrorIs(t, installSandbox(), errAnotherUpgrade)
	unlock()
	require.NoError(t, writeHostJSON(k3sRunPath(), k3s.State{State: k3s.Running}))
	assert.ErrorContains(t, installSandbox(), "k3s upgrade is running")

	// On another machine than the server, its swap takes the same lock.
	assert.Equal(t, k3s.NodeLock, filepath.Join("/var/lib/meshploy/upgrade", updaterLock))
	require.NoError(t, os.Remove(k3sRunPath()))
	orig := k3sNodeMoving
	t.Cleanup(func() { k3sNodeMoving = orig })
	k3sNodeMoving = func() bool { return true }
	assert.ErrorContains(t, installSandbox(), "upgraded from the gateway")
}

func TestAnEdgeWhoseAgentHoldsNothingBackIsUpgradedFirst(t *testing.T) {
	origDir, origAgent := meshployInstDir, clusterAgentPath
	t.Cleanup(func() { meshployInstDir, clusterAgentPath = origDir, origAgent })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"holds_for_k3s":true}`) }))
	defer srv.Close()
	meshployInstDir = t.TempDir()
	clusterAgentPath = filepath.Join(meshployInstDir, "agent")
	require.NoError(t, os.WriteFile(filepath.Join(meshployInstDir, ".env"), []byte("MESHPLOY_INSTALL=edge\nMESHPLOY_API_URL="+srv.URL+"\n"), 0o600))
	require.NoError(t, os.WriteFile(clusterAgentPath, []byte("#!/bin/sh\nexit 2\n"), 0o755))
	assert.Contains(t, k3sAPIBlocks(), "cluster agent is too old")
	require.NoError(t, os.WriteFile(clusterAgentPath, []byte("#!/bin/sh\n[ \"$1\" = holds-for-k3s ]\n"), 0o755))
	assert.Empty(t, k3sAPIBlocks())
}
