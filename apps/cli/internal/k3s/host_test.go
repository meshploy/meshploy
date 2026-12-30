package k3s

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// kubectlSays answers each kubectl get by the kind it asks for.
func kubectlSays(answers map[string]string) *Host {
	return &Host{Run: func(_, _ string, args ...string) (string, error) {
		line := strings.Join(args, " ")
		for kind, answer := range answers {
			if strings.Contains(line, "get -o json "+kind) {
				return answer, nil
			}
		}
		if strings.Contains(line, " get ") {
			return `{"items":[]}`, nil
		}
		return "", nil
	}}
}

func TestBusy(t *testing.T) {
	deployment := func(reason string) map[string]string {
		return map[string]string{"deployments": `{"items":[{"metadata":{"name":"web"},"status":{"conditions":[{"type":"Progressing","status":"True","reason":"` + reason + `"}]}}]}`}
	}
	for _, c := range []struct {
		name    string
		answers map[string]string
		backup  bool
		want    string
	}{
		{"nothing", nil, false, ""},
		{"a backup the API tells of", nil, true, "a backup"},
		{"a build", map[string]string{"jobs": `{"items":[{"metadata":{"name":"build-1"},"status":{"active":1}}]}`}, false, "build-1"},
		{"a build that ended", map[string]string{"jobs": `{"items":[{"metadata":{"name":"build-1"},"status":{}}]}`}, false, ""},
		{"a deployment", deployment("ReplicaSetUpdated"), false, "web"},
		{"a deployment that ended", deployment("NewReplicaSetAvailable"), false, ""},
		{"no answer", map[string]string{"jobs": "refused"}, false, "does not answer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := kubectlSays(c.answers).Busy(c.backup)
			assert.Equal(t, c.want == "", got == "")
			assert.Contains(t, got, c.want)
		})
	}
}

func TestBlockers(t *testing.T) {
	node := func(name, version, ready, labels string) string {
		return `{"metadata":{"name":"` + name + `","labels":{` + labels + `}},"status":{"nodeInfo":{"kubeletVersion":"` + version + `"},"conditions":[{"type":"Ready","status":"` + ready + `"}]}}`
	}
	h := kubectlSays(map[string]string{"nodes": `{"items":[` + strings.Join([]string{
		node("gateway", "v1.37.3+k3s1", "False", `"node-role.kubernetes.io/control-plane":""`),
		node("ahead", "v1.38.2+k3s1", "True", ""),
		node("long-off", "v1.36.8+k3s1", "False", ""),
		node("old", "v1.36.8+k3s1", "True", ""),
		node("fine", "v1.37.3+k3s1", "True", ""),
	}, ",") + `]}`})
	why := strings.Join(h.Blockers(Release{K3s: "v1.38.1+k3s1", MinMeshploy: "0.40.0"}, "0.33.0", true), "\n")
	for _, want := range []string{"needs 0.40.0 or later", "not validated for " + runtime.GOARCH, "The server is not ready", "ahead runs v1.38.2+k3s1, newer",
		"long-off runs v1.36.8+k3s1, too old for v1.38.1+k3s1: turn it on, or remove it", "--catch-up old", "a backup"} {
		assert.Contains(t, why, want)
	}
	assert.NotContains(t, why, "fine runs")
}

func TestOlderMeshploy(t *testing.T) {
	for _, c := range []struct {
		have, need string
		want       bool
	}{
		{"0.33.0", "0.32.0", false}, {"0.33.0", "0.33.0", false}, {"0.33.0-edge.6f74651", "0.33.0", false},
		{"0.9.0", "0.10.0", true}, {"1.0.0", "0.33.0", false}, {"0.33.0", "", false},
	} {
		assert.Equal(t, c.want, OlderMeshploy(c.have, c.need), "%s for %s", c.have, c.need)
	}
}

// onMachine runs a script as a machine would, with k3s programs that only say
// their release and a systemctl that writes down what it is asked.
func onMachine(t *testing.T, script, installed, copied string, env ...string) (did, now string, err error) {
	t.Helper()
	dir, bin := t.TempDir(), t.TempDir()
	program := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	}
	program(filepath.Join(bin, "k3s"), "echo k3s version "+installed)
	program(filepath.Join(bin, "systemctl"), "echo systemctl $* >> "+dir+"/did")
	program(filepath.Join(bin, "systemd-run"), "echo systemd-run >> "+dir+"/did")
	if copied != "" {
		program(filepath.Join(dir, "previous", "k3s"), "echo k3s version "+copied)
	}
	c := exec.Command("sh", "-c", script)
	c.Env = append([]string{"PATH=" + bin + ":" + os.Getenv("PATH"), "DIR=" + dir, "DATA=" + dir + "/data", "UNIT=revert", "DATABASE=false"}, env...)
	out, err := c.CombinedOutput()
	if err != nil {
		err = errors.New(string(out))
	}
	b, _ := os.ReadFile(filepath.Join(dir, "did"))
	version, _ := exec.Command(filepath.Join(bin, "k3s")).Output()
	return string(b), strings.TrimSpace(strings.TrimPrefix(string(version), "k3s version ")), err
}

func TestAServerThatGoesBackAlwaysRunsK3s(t *testing.T) {
	for _, c := range []struct {
		name, installed, copied, now string
		fails                        bool
	}{
		{"moved", newer, older, older, false},
		{"stopped before anything was copied", older, "", older, false},
		{"no copy left", newer, "", newer, true},
		{"the copy of an earlier upgrade", newer, "v1.36.8+k3s1", newer, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			did, now, err := onMachine(t, serverRevert, c.installed, c.copied, "FROM="+older)
			assert.Equal(t, c.fails, err != nil, "%v", err)
			assert.Equal(t, c.now, now)
			assert.True(t, strings.HasSuffix(did, "systemctl start k3s\n"), did)
		})
	}
}

func TestAMachineGoesBackOnlyToTheReleaseAskedFor(t *testing.T) {
	for _, c := range []struct {
		name, installed, copied string
		restarts, fails         bool
	}{
		{"moved", newer, older, true, false},
		{"never moved, with the copy of an earlier upgrade", older, "v1.36.8+k3s1", false, false},
		{"moved, with the copy of an earlier upgrade", newer, "v1.36.8+k3s1", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			did, _, err := onMachine(t, nodeGoBack, c.installed, c.copied, "TO="+older)
			assert.Equal(t, c.fails, err != nil, "%v", err)
			assert.Equal(t, c.restarts, strings.Contains(did, "systemd-run"))
		})
	}
}
