package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/meshploy/packages/hostagent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeK3sRun(t *testing.T, dir string, run hostagent.K3sRun) {
	t.Helper()
	require.NoError(t, os.MkdirAll(hostagent.StateDir(dir), 0o755))
	b, err := json.Marshal(run)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(hostagent.StateDir(dir), hostagent.K3sRunFile), b, 0o644))
}

func TestK3sHold(t *testing.T) {
	orig := k3sHoldEvery
	k3sHoldEvery = time.Millisecond
	t.Cleanup(func() { k3sHoldEvery = orig })
	var none *K3sHold
	assert.False(t, none.Held())

	dir := t.TempDir()
	h := &K3sHold{host: hostagent.Local(dir)}
	assert.False(t, h.Held(), "never upgraded")

	now := time.Now().UTC().Format(time.RFC3339)
	writeK3sRun(t, dir, hostagent.K3sRun{State: "running", HeartbeatAt: now})
	time.Sleep(2 * time.Millisecond)
	assert.True(t, h.Held())
	waited := make(chan struct{})
	go func() { h.Wait(t.Context()); close(waited) }()
	select {
	case <-waited:
		t.Fatal("a deployment went ahead during the upgrade")
	case <-time.After(30 * time.Millisecond):
	}
	writeK3sRun(t, dir, hostagent.K3sRun{State: "succeeded", HeartbeatAt: now})
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("still held after the upgrade")
	}

	writeK3sRun(t, dir, hostagent.K3sRun{State: "running", HeartbeatAt: "2026-01-01T00:00:00Z"})
	time.Sleep(2 * time.Millisecond)
	assert.False(t, h.Held(), "a run that went silent holds nothing")

	writeK3sRun(t, dir, hostagent.K3sRun{State: "failed", Stranded: true})
	time.Sleep(2 * time.Millisecond)
	assert.Contains(t, h.Why(), "k3s rollback", "going back would lose what changes")
	assert.False(t, h.Upgrading(), "backups and CI jobs lose nothing")
	writeK3sRun(t, dir, hostagent.K3sRun{State: "failed", RolledBack: true})
	time.Sleep(2 * time.Millisecond)
	assert.Empty(t, h.Why())
}

// slowFolder is a cluster agent that no longer answers.
type slowFolder struct {
	hostagent.Folder
	answer chan struct{}
}

func (f slowFolder) Read(string, int64) ([]byte, time.Time, error) {
	<-f.answer
	return nil, time.Time{}, errors.New("gone")
}

func TestK3sHoldDoesNotWaitForAGatewayThatIsGone(t *testing.T) {
	orig := k3sHoldPatience
	k3sHoldPatience = 10 * time.Millisecond
	t.Cleanup(func() { k3sHoldPatience = orig })
	f := slowFolder{answer: make(chan struct{})}
	defer close(f.answer)
	h := &K3sHold{host: f, run: &hostagent.K3sRun{State: "running", HeartbeatAt: time.Now().UTC().Format(time.RFC3339)}}
	start := time.Now()
	for range 5 {
		assert.True(t, h.Held(), "the last answer stands")
	}
	assert.Less(t, time.Since(start), time.Second)
}

func TestTheHostAgentIsToldOfBackups(t *testing.T) {
	dir := t.TempDir()
	h := &K3sHold{host: hostagent.Local(dir)}
	h.BackingUp()() // no host agent here: nothing to tell
	require.NoError(t, os.MkdirAll(hostagent.InboxDir(dir), 0o755))
	running := func(at time.Time) bool { return hostagent.BackupRunning(hostagent.Local(dir), at) }
	assert.False(t, running(time.Now()))

	first, second := h.BackingUp(), h.BackingUp()
	assert.True(t, running(time.Now()))
	assert.False(t, running(time.Now().Add(time.Hour)), "an API that stopped in the middle blocks nothing for long")
	first()
	assert.True(t, running(time.Now()), "the other goes on")
	second()
	assert.False(t, running(time.Now()))
	(*K3sHold)(nil).BackingUp()()
}

func TestK3sOver(t *testing.T) {
	running := &hostagent.K3sRun{ID: "1", State: "running"}
	done := &hostagent.K3sRun{ID: "1", State: "succeeded"}
	late := &hostagent.K3sRun{ID: "1", State: "succeeded", Error: "a machine stays behind"}
	assert.False(t, k3sOver(nil, nil), "never upgraded")
	assert.False(t, k3sOver(nil, running))
	assert.True(t, k3sOver(running, done))
	assert.False(t, k3sOver(done, done), "told once")
	assert.True(t, k3sOver(done, late))
}

func TestK3sForMembersNamesNoMachine(t *testing.T) {
	st := K3sStatus{
		Report: &hostagent.K3sReport{Current: "v1.37.3+k3s1", Next: "v1.37.4+k3s1", NeedsMeshploy: "0.40.0", TooOldFor: "v1.39.1+k3s1", NightBlocked: "secret-box", Error: "secret-box", Machines: []hostagent.K3sMachine{{Name: "secret-box"}}, Reboot: []string{"secret-box"}, Behind: []string{"secret-box"}},
		Run: &hostagent.K3sRun{State: "failed", Step: "Updating secret-box", RequestedBy: "secret-box", Error: "secret-box", FailedOn: "secret-box", Was: map[string]string{"secret-box": "x"}, Log: []string{"secret-box"},
			Moved: []string{"secret-box"}, Skipped: []string{"secret-box"}, Reboot: map[string]string{"secret-box": "x"}},
	}
	b, err := json.Marshal(st.forMembers())
	require.NoError(t, err)
	assert.NotContains(t, string(b), "secret-box")
	assert.Contains(t, string(b), "v1.37.4+k3s1")
	assert.Contains(t, string(b), "failed")
	assert.Contains(t, string(b), "0.40.0")
	assert.Contains(t, string(b), "v1.39.1+k3s1")
	assert.Contains(t, string(b), "owner of this server")
}
