package k3s

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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
		outside string
		want    string
	}{
		{"nothing", nil, "", ""},
		{"a backup the API tells of", nil, "a backup or a restore", "a backup"},
		{"a build", map[string]string{"jobs": `{"items":[{"metadata":{"name":"build-1"},"status":{"active":1}}]}`}, "", "build-1"},
		{"a build that ended", map[string]string{"jobs": `{"items":[{"metadata":{"name":"build-1"},"status":{}}]}`}, "", ""},
		{"a deployment", deployment("ReplicaSetUpdated"), "", "web"},
		{"a deployment that ended", deployment("NewReplicaSetAvailable"), "", ""},
		{"no answer", map[string]string{"jobs": "refused"}, "", "does not answer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := kubectlSays(c.answers).Busy(c.outside)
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
	why := strings.Join(h.Blockers(Release{K3s: "v1.38.1+k3s1", MinMeshploy: "0.40.0"}, "0.33.0", "a backup or a restore"), "\n")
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
	return inDir(t, t.TempDir(), script, installed, copied, env...)
}

func inDir(t *testing.T, dir, script, installed, copied string, env ...string) (did, now string, err error) {
	t.Helper()
	bin := t.TempDir()
	program := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	}
	program(filepath.Join(bin, "k3s"), "echo k3s version "+installed)
	program(filepath.Join(bin, "systemctl"), "echo systemctl $* >> "+dir+"/did")
	program(filepath.Join(bin, "systemd-run"), "echo systemd-run $* >> "+dir+"/did")
	program(filepath.Join(bin, "uname"), "echo x86_64")
	program(filepath.Join(bin, "flock"), `[ -z "${LOCKED:-}" ]`)
	// What it downloads is the release asked for, at -o's path.
	program(filepath.Join(bin, "curl"), `while [ "$1" != -o ]; do shift; done; printf '%s' "$NEXT" > "$2"`)
	for _, f := range []string{"db/state.db", "cred/passwd", "tls/ca.crt", "token"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, "data", f)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "data", f), nil, 0o644))
	}
	if copied != "" {
		program(filepath.Join(dir, "previous", "k3s"), "echo k3s version "+copied)
	}
	c := exec.Command("sh", "-c", strings.Replace(script, "PATH=/usr/local/sbin:", "PATH=$PATH:/usr/local/sbin:", 1))
	c.Env = append([]string{"PATH=" + bin + ":" + os.Getenv("PATH"), "DIR=" + dir, "DATA=" + dir + "/data", "UNIT=revert", "DATABASE=false", "LOCK=" + dir + "/locks/lock"}, env...)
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

// programOf is a k3s that only says its release.
func programOf(release string) string { return "#!/bin/sh\necho k3s version " + release + "\n" }

func TestTheServersSwapKeepsWhatItCanGoBackTo(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "k3s.new"), []byte(programOf(newer)), 0o755))
	did, now, err := inDir(t, dir, serverSwap, older, "v1.36.8+k3s1")
	require.NoError(t, err)
	assert.Equal(t, newer, now)
	assert.Equal(t, "systemctl stop k3s\nsystemctl start k3s\n", did)
	previous, err := exec.Command(filepath.Join(dir, "previous", "k3s")).Output()
	require.NoError(t, err)
	assert.Contains(t, string(previous), older, "the copy of an earlier upgrade is replaced")
	for _, f := range []string{"db/state.db", "cred/passwd", "tls/ca.crt", "token"} {
		assert.FileExists(t, filepath.Join(dir, "previous", f))
	}
}

func TestAMachinesSwapGoesBackByItselfUnlessKept(t *testing.T) {
	swap := func(sum string) (dir, did, now string, err error) {
		dir = t.TempDir()
		did, now, err = inDir(t, dir, nodeSwap, older, "", "NEXT="+programOf(newer), "URL_AMD64=https://k3s", "SHA_AMD64="+sum)
		return
	}
	dir, did, now, err := swap(fmt.Sprintf("%x", sha256.Sum256([]byte(programOf(newer)))))
	require.NoError(t, err)
	assert.Equal(t, newer, now)
	assert.Contains(t, did, "--unit=revert --on-active=11min /bin/sh "+dir+"/revert.sh")
	assert.Contains(t, did, "--on-active=3s systemctl restart k3s-agent")
	previous, err := exec.Command(filepath.Join(dir, "previous", "k3s")).Output()
	require.NoError(t, err)
	assert.Contains(t, string(previous), older)

	did, now, err = inDir(t, t.TempDir(), nodeSwap, older, "", "NEXT="+programOf(newer), "URL_AMD64=https://k3s", "SHA_AMD64=", "LOCKED=1")
	require.ErrorContains(t, err, "install sandbox runs on it")
	assert.Equal(t, older, now)
	assert.Empty(t, did)

	_, did, now, err = swap(strings.Repeat("0", 64))
	require.Error(t, err)
	assert.Equal(t, older, now, "a program that is not the one validated never runs")
	assert.Empty(t, did)
}

func TestAMachineThatFailsTheCommandSaysWhy(t *testing.T) {
	phase, said := "Failed", "no space left on device\n"
	h := &Host{Run: func(_, _ string, args ...string) (string, error) {
		switch line := strings.Join(args, " "); {
		case strings.Contains(line, "jsonpath={.status.phase}"):
			return phase, nil
		case strings.Contains(line, " logs "):
			return said + "apparmor=Y\n", nil
		}
		return "", nil
	}}
	_, err := h.SwapNode("box", Release{K3s: newer})
	assert.ErrorContains(t, err, "no space left on device")
	said = ""
	_, err = h.SwapNode("box", Release{K3s: newer})
	assert.EqualError(t, err, "it stopped before it was done", "it lost its power")
	phase = "Succeeded"
	apparmor, err := h.SwapNode("box", Release{K3s: newer})
	require.NoError(t, err)
	assert.True(t, apparmor)
}

func TestWhatCouldNotBeRestoredBlocksAnUpgrade(t *testing.T) {
	orig := serverData
	t.Cleanup(func() { serverData = orig })
	why := func() string {
		return strings.Join(kubectlSays(nil).Blockers(Release{K3s: newer}, "0.33.0", ""), "\n")
	}
	serverData = filepath.Join(t.TempDir(), "absent")
	assert.Contains(t, why(), "own database (SQLite)")
	assert.Contains(t, why(), "Not enough disk")

	serverData = t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(serverData, "db"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(serverData, "db", "state.db"), make([]byte, 1000), 0o600))
	assert.EqualValues(t, spareDisk+2000, diskNeeded(), "a copy kept, and one put back")
	assert.NotContains(t, why(), "SQLite")
	assert.NotContains(t, why(), "Not enough disk")
}

func TestTheServersDatabaseGoesBackWholeOrStays(t *testing.T) {
	kept := []string{"db/state.db", "cred/passwd", "tls/ca.crt", "token"}
	revert := func(dir string) (string, string, error) {
		return inDir(t, dir, serverRevert, newer, older, "FROM="+older, "DATABASE=true")
	}
	previous := func(dir, f, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, "previous", f)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "previous", f), []byte(body), 0o600))
	}
	dir := t.TempDir()
	for _, f := range kept {
		previous(dir, f, "before")
	}
	did, now, err := revert(dir)
	require.NoError(t, err)
	assert.Equal(t, older, now)
	assert.Equal(t, "systemctl stop k3s\nsystemctl start k3s\n", did)
	for _, f := range kept {
		b, err := os.ReadFile(filepath.Join(dir, "data", f))
		require.NoError(t, err)
		assert.Equal(t, "before", string(b), f)
	}
	assert.NoDirExists(t, filepath.Join(dir, "data", "meshploy-back"))

	// The last of the four cannot be copied, as on a full disk.
	dir = t.TempDir()
	for _, f := range kept[:3] {
		previous(dir, f, "before")
	}
	did, now, err = revert(dir)
	require.Error(t, err)
	assert.Equal(t, newer, now)
	assert.True(t, strings.HasSuffix(did, "systemctl start k3s\n"), did)
	for _, f := range kept {
		b, err := os.ReadFile(filepath.Join(dir, "data", f))
		require.NoError(t, err)
		assert.Empty(t, b, "%s is as it was", f)
	}
	assert.NoDirExists(t, filepath.Join(dir, "data", "meshploy-back"))
}

func TestASwapThatCannotKeepTheDatabaseChangesNothing(t *testing.T) {
	did, now, err := onMachine(t, serverSwap, older, "", "DATA=/absent")
	require.Error(t, err)
	assert.Equal(t, older, now)
	assert.Equal(t, "systemctl stop k3s\nsystemctl start k3s\n", did)
}

func TestAMachineIsWaitedForByTheClock(t *testing.T) {
	orig := nodeCommandWait
	t.Cleanup(func() { nodeCommandWait = orig })
	nodeCommandWait = 50 * time.Millisecond
	asked := 0
	h := &Host{Run: func(_, _ string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "jsonpath={.status.phase}") {
			asked++
			time.Sleep(60 * time.Millisecond)
		}
		return "Running", nil
	}}
	_, err := h.onNode("box", "true")
	assert.ErrorContains(t, err, "within 50ms")
	assert.Equal(t, 1, asked, "however slow the cluster is to answer")
}
