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
