package k3s

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	// Dir holds the program and the database an upgrade can go back to, on
	// each machine. Root only: the database holds the cluster's secrets.
	Dir        = "/var/lib/meshploy/k3s"
	nodeRevert = "meshploy-k3s-revert"
	// NodeLock is the lock of the machine's own upgrades, as the CLI takes it.
	NodeLock = "/var/lib/meshploy/upgrade/lock"
	// spareDisk is room for the new program and what k3s unpacks from it.
	spareDisk = 1 << 30
)

// Seams replaced by tests.
var (
	serverData = "/var/lib/rancher/k3s/server"
	// nodeCommandWait is how long a machine has to run a command.
	nodeCommandWait = 5 * time.Minute
)

// Host is the cluster seen from its server, as root.
type Host struct {
	// Run runs a command with input and returns what it printed.
	Run func(input, name string, args ...string) (string, error)
	// Fetch puts the program at url in dest once it matches sha256.
	Fetch func(url, dest, sha256 string) error
}

func programURL(release, arch string) string {
	name := "k3s"
	if arch != "amd64" {
		name += "-" + arch
	}
	return "https://github.com/k3s-io/k3s/releases/download/" + strings.Replace(release, "+", "%2B", 1) + "/" + name
}

func (h *Host) kubectl(args ...string) (string, error) {
	return h.Run("", "k3s", append([]string{"kubectl", "--request-timeout=20s"}, args...)...)
}

func (h *Host) get(into any, args ...string) error {
	out, err := h.kubectl(append([]string{"get", "-o", "json"}, args...)...)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(out), into)
}

type condition struct{ Type, Status, Reason string }

// Nodes lists the cluster's machines.
func (h *Host) Nodes() ([]Node, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name   string
				Labels map[string]string
			}
			Status struct {
				Conditions []condition
				NodeInfo   struct{ BootID, KubeletVersion, ContainerRuntimeVersion string }
			}
		}
	}
	if err := h.get(&list, "nodes"); err != nil {
		return nil, err
	}
	var nodes []Node
	for _, i := range list.Items {
		_, server := i.Metadata.Labels["node-role.kubernetes.io/control-plane"]
		n := Node{Name: i.Metadata.Name, Server: server, Version: i.Status.NodeInfo.KubeletVersion,
			Runtime: i.Status.NodeInfo.ContainerRuntimeVersion, BootID: i.Status.NodeInfo.BootID}
		for _, c := range i.Status.Conditions {
			n.Ready = n.Ready || c.Type == "Ready" && c.Status == "True"
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

type workloads struct {
	Items []struct {
		Kind     string
		Metadata struct{ Namespace, Name string }
		Status   struct {
			ReadyReplicas, NumberReady, Active int
			Conditions                         []condition
		}
	}
}

// Apps counts the ready copies of every workload.
func (h *Host) Apps() (map[string]int, error) {
	var list workloads
	if err := h.get(&list, "deployments,statefulsets,daemonsets", "-A"); err != nil {
		return nil, err
	}
	apps := map[string]int{}
	for _, i := range list.Items {
		apps[i.Metadata.Namespace+"/"+i.Metadata.Name] = i.Status.ReadyReplicas + i.Status.NumberReady
	}
	return apps, nil
}

// NoAnswer is Busy's answer when the cluster gives none.
const NoAnswer = "The cluster does not answer."

// Busy says what Meshploy is doing in the cluster that moving a machine would
// cut: a build, a job or a deployment, or outside, what the cluster does not
// show, such as a backup.
func (h *Host) Busy(outside string) string {
	what, err := h.busy(outside)
	if err != nil {
		return NoAnswer
	}
	if what == "" {
		return ""
	}
	return "Under way: " + what + ". Wait for it to finish."
}

func (h *Host) busy(outside string) (string, error) {
	if outside != "" {
		return outside, nil
	}
	var jobs, apps workloads
	if err := h.get(&jobs, "jobs", "-A", "-l", "managed-by=meshploy"); err != nil {
		return "", err
	}
	for _, j := range jobs.Items {
		if j.Status.Active > 0 {
			return "a build or a job (" + j.Metadata.Name + ")", nil
		}
	}
	if err := h.get(&apps, "deployments", "-A"); err != nil {
		return "", err
	}
	for _, d := range apps.Items {
		for _, c := range d.Status.Conditions {
			if c.Type == "Progressing" && c.Status == "True" && c.Reason != "NewReplicaSetAvailable" {
				return "a deployment (" + d.Metadata.Name + ")", nil
			}
		}
	}
	return "", nil
}

// Blockers is everything that keeps this cluster from moving to r now, in
// words for the console. meshploy is the version running here, and outside as
// Busy takes it.
func (h *Host) Blockers(r Release, meshploy, outside string) []string {
	var why []string
	if OlderMeshploy(meshploy, r.MinMeshploy) {
		why = append(why, "Update Meshploy first: this k3s release needs "+r.MinMeshploy+" or later.")
	}
	if r.SHA256[runtime.GOARCH] == "" {
		why = append(why, "This k3s release was not validated for "+runtime.GOARCH+".")
	}
	if _, err := os.Stat(filepath.Join(serverData, "db", "state.db")); err != nil {
		why = append(why, "The cluster does not keep its data in k3s's own database (SQLite), which Meshploy could not restore.")
	}
	if free, need := freeBytes(serverData), diskNeeded(); free < need {
		why = append(why, fmt.Sprintf("Not enough disk: %d MB free, %d MB needed.", free>>20, need>>20))
	}
	nodes, err := h.Nodes()
	if err != nil {
		return append(why, NoAnswer)
	}
	for _, n := range nodes {
		switch {
		case n.Server && !n.Ready:
			why = append(why, "The server is not ready.")
		case !n.Server && Compare(n.Version, r.K3s) > 0:
			why = append(why, n.Name+" runs "+n.Version+", newer than "+r.K3s+".")
		case !n.Server && !withinOneMinor(n.Version, r.K3s):
			do := "turn it on, or remove it from the cluster"
			if n.Ready {
				do = "update it first with sudo meshploy k3s upgrade --catch-up " + n.Name
			}
			why = append(why, n.Name+" runs "+n.Version+", too old for "+r.K3s+": "+do+".")
		}
	}
	if what := h.Busy(outside); what != "" {
		why = append(why, what)
	}
	if len(why) == 0 {
		if err := h.Probe(); err != nil {
			why = append(why, "A test pod does not run on the cluster as it is: "+err.Error()+".")
		}
	}
	return why
}

func withinOneMinor(from, to string) bool {
	x, okA := parse(from)
	y, okB := parse(to)
	return okA && okB && x.major == y.major && y.minor-x.minor <= 1
}

// OlderMeshploy compares two Meshploy versions, a build's commit left out.
func OlderMeshploy(have, need string) bool {
	var a, b number
	fmt.Sscanf(have, "%d.%d.%d", &a.major, &a.minor, &a.patch)
	fmt.Sscanf(need, "%d.%d.%d", &b.major, &b.minor, &b.patch)
	return cmp.Or(cmp.Compare(a.major, b.major), cmp.Compare(a.minor, b.minor), cmp.Compare(a.patch, b.patch)) < 0
}

// diskNeeded is room for the database twice: kept beside, and put back whole
// before the other goes.
func diskNeeded() int64 { return 2*dirSize(filepath.Join(serverData, "db")) + spareDisk }

func freeBytes(path string) int64 {
	var fs syscall.Statfs_t
	if syscall.Statfs(path, &fs) != nil {
		return 0
	}
	return int64(fs.Bavail) * int64(fs.Bsize)
}

// dirSize leaves out what it cannot read: k3s adds and removes files meanwhile.
func dirSize(dir string) (size int64) {
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

// Probe runs a pod that asks the cluster's DNS for a name.
func (h *Host) Probe() error {
	_, _ = h.kubectl("delete", "pod", "meshploy-k3s-probe", "-n", "kube-system", "--ignore-not-found", "--now")
	out, err := h.kubectl("run", "meshploy-k3s-probe", "-n", "kube-system", "--image=busybox:stable",
		"--image-pull-policy=IfNotPresent", "--restart=Never", "--rm", "--attach", "--quiet",
		"--pod-running-timeout=60s", "--request-timeout=0", "--",
		"nslookup", "kubernetes.default.svc.cluster.local")
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// placeK3s puts $new in place as k3s. SELinux only starts a program that
// carries the label the installed one has, and a moved file keeps its own. The
// sync is for a power cut: without it k3s, or the copy to go back to, can come
// back empty.
const placeK3s = `mv "$new" "$bin.new"
if [ -e /sys/fs/selinux/enforce ]; then chcon --reference="$bin" "$bin.new"; fi
sync
mv "$bin.new" "$bin"`

// releaseOf prints the release of the k3s program at $1.
const releaseOf = `release() { "$1" --version 2>/dev/null | awk 'NR==1{print $3}'; }`

const appArmorFile = "/sys/module/apparmor/parameters/enabled"

// serverSwap runs with k3s stopped: what it copies is then whole, and the
// containers keep running meanwhile.
const serverSwap = `set -eu
bin=$(readlink -f "$(command -v k3s)")
install -d -m 700 "$DIR"
rm -rf "$DIR/previous.new"; install -d -m 700 "$DIR/previous.new"
cp -p "$bin" "$DIR/previous.new/k3s"
systemctl stop k3s
if ! cp -a "$DATA/db" "$DATA/cred" "$DATA/tls" "$DATA/token" "$DIR/previous.new/"; then
  systemctl start k3s; exit 1
fi
rm -rf "$DIR/previous"; mv "$DIR/previous.new" "$DIR/previous"
new="$DIR/k3s.new"
` + placeK3s + `
systemctl start k3s`

// SwapServer keeps the server's program and database, and starts r.
func (h *Host) SwapServer(r Release) (bool, error) {
	if err := os.MkdirAll(Dir, 0o700); err != nil {
		return false, err
	}
	if err := h.Fetch(programURL(r.K3s, runtime.GOARCH), filepath.Join(Dir, "k3s.new"), r.SHA256[runtime.GOARCH]); err != nil {
		return false, err
	}
	_, err := h.script(serverSwap)
	enabled, _ := os.ReadFile(appArmorFile)
	return strings.HasPrefix(string(enabled), "Y"), err
}

// serverRevert leaves k3s running whatever it finds, even with nothing to go
// back to: the swap stops it before anything else. What goes back is copied
// whole first, so a full disk leaves the database that is there.
const serverRevert = `set -eu
back="$DATA/meshploy-back"
trap 'rm -rf "$back"; systemctl start k3s' EXIT
bin=$(readlink -f "$(command -v k3s)")
` + releaseOf + `
if [ "$(release "$bin")" = "$FROM" ]; then exit 0; fi
if [ "$(release "$DIR/previous/k3s")" != "$FROM" ]; then
  echo "no copy of $FROM to go back to"; exit 1
fi
if [ "$DATABASE" = true ]; then
  rm -rf "$back"; install -d -m 700 "$back"
  for f in db cred tls token; do cp -a "$DIR/previous/$f" "$back/"; done
fi
cp -p "$DIR/previous/k3s" "$DIR/k3s.new"; new="$DIR/k3s.new"
systemctl stop k3s
if [ "$DATABASE" = true ]; then
  for f in db cred tls token; do rm -rf "$DATA/$f"; mv "$back/$f" "$DATA/"; done
  rm -rf "$back"
fi
` + placeK3s + `
trap - EXIT
systemctl start k3s`

// RevertServer starts the release the server had, with the database it had
// when that is asked for.
func (h *Host) RevertServer(from string, database bool) error {
	_, err := h.script(serverRevert, "FROM="+from, fmt.Sprintf("DATABASE=%t", database))
	return err
}

func (h *Host) script(body string, env ...string) (string, error) {
	args := append([]string{"DIR=" + Dir, "DATA=" + serverData}, env...)
	out, err := h.Run(body, "env", append(args, "sh", "-s")...)
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, strings.TrimSpace(out))
	}
	return out, nil
}

// nodeSwap leaves the restart to systemd: the pod it runs in is reached
// through the k3s it restarts. The timer is what brings a machine back that
// lost the cluster; KeepNode stops it. Its 11 minutes are longer than the ten a
// machine has to come back (k3sTries and k3sWait in cmd): shorter, it would
// undo a machine still being waited for.
const nodeSwap = `set -eu
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin; export PATH
case "$(uname -m)" in x86_64) url=$URL_AMD64 sum=$SHA_AMD64 ;; aarch64) url=$URL_ARM64 sum=$SHA_ARM64 ;; *) echo "unsupported architecture"; exit 1 ;; esac
# install sandbox restarts k3s too, under this lock.
if command -v flock >/dev/null; then
  mkdir -p "$(dirname "$LOCK")"; exec 9>>"$LOCK"
  flock -w 120 9 || { echo "meshploy install sandbox runs on it"; exit 1; }
fi
bin=$(readlink -f "$(command -v k3s)")
install -d -m 700 "$DIR" "$DIR/previous"
curl -fsSL --retry 3 -o "$DIR/k3s.new" "$url"
echo "$sum  $DIR/k3s.new" | sha256sum -c - >/dev/null
chmod 755 "$DIR/k3s.new"
cp -p "$bin" "$DIR/previous/k3s"
{
  echo "set -eu; bin=$bin; new=$DIR/k3s.back; cp -p $DIR/previous/k3s $DIR/k3s.back"
  cat <<'PLACE'
` + placeK3s + `
systemctl restart k3s-agent
PLACE
} > "$DIR/revert.sh"
systemctl stop $UNIT.timer 2>/dev/null || true
systemd-run --quiet --collect --unit=$UNIT --on-active=11min /bin/sh "$DIR/revert.sh"
new="$DIR/k3s.new"
` + placeK3s + `
systemd-run --quiet --collect --on-active=3s systemctl restart k3s-agent
echo "apparmor=$(cat ` + appArmorFile + ` 2>/dev/null || true)"`

const nodeKeep = `systemctl stop $UNIT.timer`

// nodeGoBack checks both programs: the copy may be of an upgrade before the
// one being undone, when that one never got as far as replacing anything.
const nodeGoBack = `set -eu
systemctl stop $UNIT.timer 2>/dev/null || true
` + releaseOf + `
[ "$(release "$(readlink -f "$(command -v k3s)")")" != "$TO" ] || exit 0
[ "$(release "$DIR/previous/k3s")" = "$TO" ] || { echo "no copy of $TO to go back to"; exit 1; }
systemd-run --quiet --collect --on-active=3s /bin/sh "$DIR/revert.sh"`

func (h *Host) SwapNode(name string, r Release) (bool, error) {
	out, err := h.onNode(name, nodeSwap,
		"URL_AMD64", programURL(r.K3s, "amd64"), "SHA_AMD64", r.SHA256["amd64"],
		"URL_ARM64", programURL(r.K3s, "arm64"), "SHA_ARM64", r.SHA256["arm64"])
	return strings.Contains(out, "apparmor=Y"), err
}

// NodeMoving is whether this machine is being moved to another release from
// its server. The timer says so, and a restart of the machine ends it.
func NodeMoving() bool {
	return exec.Command("systemctl", "is-active", "--quiet", nodeRevert+".timer").Run() == nil
}

func (h *Host) KeepNode(name string) error {
	_, err := h.onNode(name, nodeKeep)
	return err
}

func (h *Host) RevertNode(name, to string) error {
	_, err := h.onNode(name, nodeGoBack, "TO", to)
	return err
}

// onNode runs script as root on a machine, in a short privileged pod, as the
// API's image cleanup does.
func (h *Host) onNode(node, script string, env ...string) (string, error) {
	type m = map[string]any
	vars := []m{{"name": "DIR", "value": Dir}, {"name": "UNIT", "value": nodeRevert}, {"name": "LOCK", "value": NodeLock}}
	for i := 0; i < len(env); i += 2 {
		vars = append(vars, m{"name": env[i], "value": env[i+1]})
	}
	pod := fmt.Sprintf("meshploy-k3s-%d", time.Now().UnixNano())
	body, err := json.Marshal(m{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": m{"name": pod, "namespace": "kube-system", "labels": m{"app": "meshploy-k3s", "managed-by": "meshploy"}},
		"spec": m{
			// The host's network too: its resolver answers on the loopback.
			"nodeName": node, "hostPID": true, "hostNetwork": true, "restartPolicy": "Never", "terminationGracePeriodSeconds": 0,
			"tolerations": []m{{"operator": "Exists"}},
			"containers": []m{{
				"name": "k3s", "image": "busybox:stable", "imagePullPolicy": "IfNotPresent",
				"command": []string{"chroot", "/host", "/bin/sh", "-c", script}, "env": vars,
				"securityContext": m{"privileged": true},
				"volumeMounts":    []m{{"name": "host", "mountPath": "/host"}},
			}},
			"volumes": []m{{"name": "host", "hostPath": m{"path": "/"}}},
		},
	})
	if err != nil {
		return "", err
	}
	if out, err := h.Run(string(body), "k3s", "kubectl", "create", "-f", "-"); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(out))
	}
	defer h.kubectl("delete", "pod", pod, "-n", "kube-system", "--now", "--wait=false")
	for start := time.Now(); time.Since(start) < nodeCommandWait; time.Sleep(2 * time.Second) {
		phase, _ := h.kubectl("get", "pod", pod, "-n", "kube-system", "-o", "jsonpath={.status.phase}")
		if phase == "Succeeded" || phase == "Failed" {
			out, _ := h.kubectl("logs", pod, "-n", "kube-system")
			if phase == "Failed" {
				why, _, _ := strings.Cut(out, "apparmor=") // what nodeSwap answers is no reason
				return out, errors.New(cmp.Or(strings.TrimSpace(why), "it stopped before it was done"))
			}
			return out, nil
		}
	}
	return "", fmt.Errorf("it did not run the command within %s", nodeCommandWait)
}
