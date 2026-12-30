package cmd

import (
	"io"
	"os"
	"path/filepath"
	"testing"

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
	hostDir, upgradeDir, k3sTries = t.TempDir(), t.TempDir(), 1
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
}

func (c *lateMachine) Nodes() ([]k3s.Node, error) {
	server, err := c.oneServer.Nodes()
	return append(server, c.late), err
}
func (c *lateMachine) KeepNode(string) error { return nil }
func (c *lateMachine) SwapNode(name string, r k3s.Release) (bool, error) {
	c.did = append(c.did, name+" to "+r.K3s)
	c.late.Version = r.K3s
	return false, nil
}
func (c *lateMachine) RevertNode(name, to string) error {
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
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.Empty(t, st.Skipped)
	require.NoError(t, catchUp("late"))
	assert.Equal(t, []string{"late to v1.37.4+k3s1"}, c.did, "nothing left to do the second time")

	// One that went off before it could be taken back with the others.
	c.did, c.version = nil, "v1.37.3+k3s1"
	require.NoError(t, catchUp("late"))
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
}

func TestTheNextUpgradeKeepsARestartStillDue(t *testing.T) {
	keeperFixture(t, &k3s.State{State: k3s.Succeeded, Reboot: map[string]string{"late": "1", "gateway": "0"}})
	c := &lateMachine{oneServer: oneServer{version: "v1.37.3+k3s1"}, late: k3s.Node{Name: "late", BootID: "1", Version: "v1.37.3+k3s1"}}
	k3sCluster = func() k3s.Cluster { return c }
	require.NoError(t, k3sUpgrade(io.Discard, k3sOptions{}))
	st, err := readK3sRun()
	require.NoError(t, err)
	assert.Equal(t, "v1.37.4+k3s1", st.To)
	assert.Equal(t, map[string]string{"late": "1"}, st.Reboot)
}
