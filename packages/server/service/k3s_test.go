package service

import (
	"encoding/json"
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
}

func TestK3sOver(t *testing.T) {
	running := &hostagent.K3sRun{ID: "1", State: "running"}
	done := &hostagent.K3sRun{ID: "1", State: "succeeded"}
	late := &hostagent.K3sRun{ID: "1", State: "succeeded", Error: "a machine stays behind"}
	assert.False(t, k3sOver(nil, running))
	assert.True(t, k3sOver(running, done))
	assert.False(t, k3sOver(done, done), "told once")
	assert.True(t, k3sOver(done, late))
}

func TestK3sForMembersNamesNoMachine(t *testing.T) {
	st := K3sStatus{
		Report: &hostagent.K3sReport{Current: "v1.37.3+k3s1", Next: "v1.37.4+k3s1", Error: "secret-box", Machines: []hostagent.K3sMachine{{Name: "secret-box"}}, Reboot: []string{"secret-box"}, Behind: []string{"secret-box"}},
		Run: &hostagent.K3sRun{State: "failed", Step: "Updating secret-box", RequestedBy: "secret-box", Error: "secret-box", Log: []string{"secret-box"},
			Moved: []string{"secret-box"}, Skipped: []string{"secret-box"}, Reboot: map[string]string{"secret-box": "x"}},
	}
	b, err := json.Marshal(st.forMembers())
	require.NoError(t, err)
	assert.NotContains(t, string(b), "secret-box")
	assert.Contains(t, string(b), "v1.37.4+k3s1")
	assert.Contains(t, string(b), "failed")
}
