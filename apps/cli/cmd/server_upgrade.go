package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/meshploy/apps/cli/internal/edgeconfig"
	"github.com/spf13/cobra"
)

const meshployRepo = "meshploy/meshploy"

// meshployInstDir is where get.sh lays down deploy/. A var, not a const, so
// tests can point the .env helpers at a temporary directory.
var meshployInstDir = "/opt/meshploy"

// upgradeBackupDirName holds what the last upgrade replaced, inside the install
// directory so uninstalling removes it with the rest. Mode 0700, because it
// holds a copy of .env.
const upgradeBackupDirName = ".upgrade-previous"

// protectedUpgradePaths are never written by an upgrade: they hold values
// rendered at install time, or runtime state. The tarball extraction already
// excludes them; installStaged checks again so that guarantee does not rest on
// tar alone.
//
// caddy/Caddyfile and coredns/Corefile are here because they are generated from
// the edge snapshot rather than shipped. A release that replaced them would put
// a template where a rendered file belongs, and the render that follows would
// only have to undo it.
var protectedUpgradePaths = []string{
	".env", "coredns/zones", "coredns/Corefile",
	"caddy/Caddyfile", "caddy/conf.d",
	"headscale/config/config.yaml", "headscale/data",
}

// Seams replaced by tests.
var (
	upgradeRefFor = resolveUpgradeRef
	fetchDeploy   = downloadDeployTarball
	composeExec   = func(dir, runtime string, args ...string) error {
		c := exec.Command(runtime, append([]string{"compose"}, args...)...)
		c.Dir = dir
		c.Env = composeEnv(dir)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		return c.Run()
	}
	runtimeOutput = func(dir, runtime string, args ...string) ([]byte, error) {
		c := exec.Command(runtime, args...)
		c.Dir = dir
		c.Env = composeEnv(dir)
		return c.Output()
	}
	runtimeExec = func(runtime string, args ...string) error {
		return sysCmd(runtime, args...)
	}
	lookPath = exec.LookPath
	// Seams for the published-port restriction, so a test can exercise it
	// without a k3s to restart.
	nodePortDropin = "/etc/rancher/k3s/config.yaml.d/20-nodeport-addresses.yaml"
	imageGCDropin  = "/etc/rancher/k3s/config.yaml.d/30-image-cleanup.yaml"
	imageAgeConf   = "/var/lib/rancher/k3s/agent/etc/kubelet.conf.d/30-meshploy-image-cleanup.conf"
	k3sRelease     = func() string {
		out, err := exec.Command("k3s", "--version").Output()
		if err != nil {
			return ""
		}
		if f := strings.Fields(string(out)); len(f) >= 3 {
			return f[2]
		}
		return ""
	}
	systemctlRestart = func(unit string) error { return sysCmd("systemctl", "restart", unit) }
	verifyStack      = func(ctx context.Context) error {
		return waitForHealthyStack(ctx, stackChecks(), upgradeHealthTimeout)
	}
)

var serverUpgradeCmd = &cobra.Command{
	Use:   "server-upgrade",
	Short: "Sync deploy configs and pull latest images on this gateway server",
	Long: `Upgrades this gateway: downloads the deploy/ configuration for the release
and pulls its images, then installs the configuration, restarts the services
and checks that they answer.

Nothing changes until the download and the pull have both succeeded, so a
failure there leaves the server as it was. If the restart or the check fails,
the previous configuration and images are put back and the services restarted
on them; --no-rollback leaves the failed state in place for inspection instead.
The files an upgrade replaces are kept in /opt/meshploy/.upgrade-previous until
the next one. Database migrations the new version ran are not undone.

Must be run as root on the gateway server (sudo meshploy server-upgrade).

By default pulls the latest stable release. Use --edge to follow the main branch.
Use --no-sync to skip the config download (e.g. when CI has already rsync'd configs).

Enterprise
  --ee switches this install to the Enterprise images, API and console.
  Activate the licence in the console first (Settings → Licence); this command
  then reads which image that licence grants and points the stack at it and
  its console image.

  Nothing else changes: the licence is already stored server-side and every
  feature gate reads it at runtime, so the images are the whole difference
  between a Community and an Enterprise install.

  The Enterprise images are built from each Community release shortly after
  it. Until the ones for the release being installed are published, an
  Enterprise upgrade or switch stops before changing anything.

  Without --ee, a licensed install running the stock image is told about it and
  left alone — a routine upgrade should not silently change which product is
  running.`,
	RunE: runServerUpgrade,
}

type serverUpgradeOptions struct {
	pat string
	// from is a local build's bundle (scripts/ship.sh): upgrade from it
	// instead of GitHub and ghcr.
	from       string
	edge       bool
	noSync     bool
	noRollback bool
	ee         bool
	eeImage    string
}

func runServerUpgrade(cmd *cobra.Command, _ []string) error {
	var o serverUpgradeOptions
	o.pat, _ = cmd.Flags().GetString("token")
	if o.pat == "" {
		o.pat = os.Getenv("GITHUB_PAT")
	}
	o.edge, _ = cmd.Flags().GetBool("edge")
	o.noSync, _ = cmd.Flags().GetBool("no-sync")
	o.noRollback, _ = cmd.Flags().GetBool("no-rollback")
	o.ee, _ = cmd.Flags().GetBool("ee")
	o.eeImage, _ = cmd.Flags().GetString("ee-image")
	o.from, _ = cmd.Flags().GetString("from")
	if o.from != "" && (o.edge || o.noSync || o.ee) {
		return fmt.Errorf("--from installs a local build: it cannot be combined with --edge, --no-sync or --ee")
	}
	if o.ee && isEdgeInstall() {
		// The API whose image Enterprise replaces runs where the platform does.
		return errors.New("this server is an edge whose platform runs elsewhere: Enterprise is chosen where the platform runs")
	}

	if !o.noSync && os.Getuid() != 0 {
		return fmt.Errorf("must be run as root — try: sudo meshploy server-upgrade")
	}
	if err := noK3sUpgrade(); err != nil {
		return err
	}
	unlock, ok, err := lockUpgrades(serverUpgradeLock)
	switch {
	case o.noSync && errors.Is(err, fs.ErrPermission):
		// Without root, which --no-sync does not ask for, there is no lock.
	case err != nil:
		return err
	case !ok:
		return errAnotherUpgrade
	default:
		defer unlock()
	}
	return serverUpgrade(cmd.Context(), o)
}

// serverUpgrade applies a release in an order that can be undone.
//
// Everything that can fail without touching the running stack goes first: the
// download into a private staging directory and the image pull. Only then are
// the live files replaced and the services restarted, with every replaced file
// saved and every running image recorded, so a restart that fails or a stack
// that does not come back can be put back as it was.
func serverUpgrade(ctx context.Context, o serverUpgradeOptions) error {
	restrictEnvFile()
	runtime := detectContainerRuntime()
	// An edge's platform runs elsewhere: its compose file holds no API,
	// console, database or Headscale, so nothing here is Enterprise's, and the
	// cluster agent is upgraded with the rest.
	edge := isEdgeInstall()

	// Download into a private directory first. Nothing live has changed yet,
	// so a failed download leaves the server exactly as it was.
	var staged, ref string
	if o.from != "" {
		fmt.Printf("Upgrading from the local build in %s…\n", o.from)
		var err error
		staged, err = os.MkdirTemp("", "meshploy-upgrade-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(staged)
		if err := stageLocalDeploy(o.from, staged); err != nil {
			return err
		}
	} else if !o.noSync {
		var err error
		ref, err = upgradeRefFor(o.pat, o.edge)
		if err != nil {
			return err
		}
		if o.edge {
			fmt.Println("Upgrading from edge (main)…")
		} else {
			fmt.Printf("Upgrading to stable release %s…\n", ref)
		}
		// MkdirTemp creates it 0700: it gets a copy of .env for the pull.
		staged, err = os.MkdirTemp("", "meshploy-upgrade-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(staged)

		fmt.Println("Downloading deploy configs…")
		if err := fetchDeploy(o.pat, ref, staged); err != nil {
			return err
		}
	}

	// From here on, every change is recorded so a failure can put it back.
	snap, err := newConfigSnapshot(filepath.Join(meshployInstDir, upgradeBackupDirName))
	if err != nil {
		return fmt.Errorf("prepare %s: %w", upgradeBackupDirName, err)
	}
	if err := snap.save(meshployInstDir, ".env"); err != nil {
		return fmt.Errorf("save .env: %w", err)
	}
	images, err := recordRunningImages(runtime)
	if err != nil {
		fmt.Printf("warning: could not record the running images, so a rollback would keep the new ones: %v\n", err)
	}

	// Sync MESHPLOY_CHANNEL in .env so image pulls match the chosen channel.
	channel := "latest"
	switch {
	case o.from != "":
		channel = localChannel
	case o.edge:
		channel = "main"
	}
	if err := syncEnvChannel(channel); err != nil {
		fmt.Printf("warning: could not update MESHPLOY_CHANNEL in .env: %v\n", err)
	}

	// Enterprise image selection. Explicit --ee switches; otherwise a licensed
	// install running the stock image just gets told, because a routine upgrade
	// should not silently change which product is running.
	scope := ""
	if !edge {
		scope = entitledRegistryScope()
	}
	if edge {
		// Nothing to choose: see above.
	} else if o.ee {
		eeImage := o.eeImage
		if eeImage == "" {
			img, err := eeImageFromScope(scope)
			if err != nil {
				return putBackBeforeRestart(snap, err)
			}
			eeImage = img
		}
		if err := applyEEImage(runtime, eeImage, o.pat); err != nil {
			return putBackBeforeRestart(snap, err)
		}
	} else {
		if err := completeEEImages(); err != nil {
			return putBackBeforeRestart(snap, err)
		}
		eeNotice(currentAPIImage(), scope)
	}

	// Pull before the live configuration changes. From the staging directory,
	// with a copy of the .env just written, so the pull resolves the tags the
	// restarted stack will use; --no-sync has its configuration in place
	// already.
	pullDir := meshployInstDir
	if staged != "" {
		if err := copyFileKeepMode(filepath.Join(meshployInstDir, ".env"), filepath.Join(staged, ".env")); err != nil {
			return putBackBeforeRestart(snap, err)
		}
		pullDir = staged
	}
	var loaded []string
	if o.from != "" {
		if loaded, err = loadLocalImages(runtime, o.from); err != nil {
			return putBackBeforeRestart(snap, err)
		}
		fmt.Println("Pulling the images not shipped…")
		if err := ensureLocalImages(pullDir, runtime); err != nil {
			return putBackBeforeRestart(snap, err)
		}
		if err := publishLocalBuilder(runtime, loaded); err != nil {
			return putBackBeforeRestart(snap, err)
		}
	} else {
		fmt.Println("Pulling images…")
		if err := pullStackImages(pullDir, runtime); err != nil {
			return putBackBeforeRestart(snap, err)
		}
		// A published release builds with its own builder, not one shipped
		// with an earlier local build.
		forgetLocalBuilder()
	}

	// Only with a known release: --no-sync installs nothing, so there is no
	// release to hold the Enterprise images to.
	if ref != "" && !edge {
		if err := checkEnterpriseImages(pullDir, runtime, ref, channel); err != nil {
			return putBackBeforeRestart(snap, err)
		}
	}

	// What an earlier change to the edge replaced is not this upgrade's to put
	// back: an install's change created the whole configuration, and undoing it
	// would delete it.
	if err := edgeconfig.ForgetPrevious(meshployInstDir); err != nil {
		return putBackBeforeRestart(snap, fmt.Errorf("prepare the edge configuration's rollback: %w", err))
	}

	fail := func(err error) error {
		// The generator keeps its own record of what it replaced, including the
		// zone files this snapshot never knew about - it owns those files now,
		// so it owns putting them back. A rollback that undid only the Corefile
		// and the Caddyfile would leave CoreDNS serving zones for a
		// configuration that is no longer in place.
		if !o.noRollback {
			_ = edgeconfig.Restore(meshployInstDir)
		}
		return rollBack(ctx, runtime, snap, images, err, o.noRollback)
	}

	if staged != "" {
		fmt.Println("Installing deploy configs…")
		if err := installStaged(staged, meshployInstDir, snap); err != nil {
			return fail(fmt.Errorf("install deploy configs: %w", err))
		}
		fmt.Println("✔  Deploy configs synced")
	}

	// The edge configuration is generated, not shipped, so a template change in
	// a release reaches a server only by being rendered here: it ships as code
	// in this binary rather than as a file in the tarball. Rendering compares
	// with what is on disk and writes nothing when they match, so an upgrade
	// that changed no template costs nothing.
	fmt.Println("Generating the edge configuration…")
	edgeChanges, err := applyEdgeConfigFromEnv(os.Stdout)
	if err != nil {
		return fail(fmt.Errorf("edge configuration: %w", err))
	}

	// docker-compose mounts the updater's folders and the host agent's
	// reports into the API.
	if err := ensureUpgradeDirs(); err != nil {
		fmt.Printf("warning: could not create %s: %v\n", upgradeDir, err)
	}
	if err := ensureHostDirs(); err != nil {
		fmt.Printf("warning: could not create %s: %v\n", hostDir, err)
	}

	fmt.Println("Restarting services…")
	if err := composeRun(runtime, restartArgs(runtime)...); err != nil {
		return fail(fmt.Errorf("compose up: %w", err))
	}

	// up -d recreates a container only when its compose definition changes, not
	// when a file it mounts does, so newly generated configuration would sit on
	// disk unserved until each service next happened to restart. Only the
	// services whose files changed are recreated. Certificates live in the
	// caddy_data volume and Headscale's state in its data directory; both
	// survive the recreate.
	for _, svc := range localServicesToRecreate(loaded) {
		fmt.Printf("Recreating %s on the image just loaded…\n", svc)
		if err := composeRun(runtime, "up", "-d", "--force-recreate", "--no-deps", svc); err != nil {
			return fail(fmt.Errorf("recreate %s: %w", svc, err))
		}
	}
	for _, svc := range servicesToRecreate(edgeChanges) {
		fmt.Printf("Recreating %s to load its new configuration…\n", svc)
		if err := composeRun(runtime, "up", "-d", "--force-recreate", svc); err != nil {
			return fail(fmt.Errorf("recreate %s: %w", svc, err))
		}
	}

	fmt.Println("Checking that the services answer…")
	if err := verifyStack(ctx); err != nil {
		return fail(err)
	}

	// The platform reaches this cluster through its agent, which follows the
	// CLI's release; the old one keeps serving if the new one cannot be had.
	if edge {
		if err := upgradeAgent(o); err != nil {
			fmt.Printf("warning: the cluster agent was not upgraded: %v\n", err)
		}
	}

	// Meshploy's mesh follows the release too, restarted only when its build
	// changed; the old one keeps the machine on the mesh if the new one cannot
	// be had.
	if err := upgradeMesh(o); err != nil {
		fmt.Printf("warning: Meshploy's mesh was not upgraded (sudo meshploy mesh install tries again): %v\n", err)
	}

	// Published ports on the mesh only. Left to last: it restarts k3s, which
	// running pods survive but a deploy in flight does not, and everything above
	// has already succeeded by here.
	if err := restrictNodePorts(); err != nil {
		fmt.Printf("warning: could not keep published ports on the mesh: %v\n", err)
	}
	if err := cleanImagesDaily(); err != nil {
		fmt.Printf("warning: could not set the daily image cleanup: %v\n", err)
	}

	// Upgrades now run through the host agent; retire the path unit earlier
	// versions installed, so the two never race for a request. When this
	// upgrade was started by that unit, its run still finishes.
	if err := retireUpgradeWatcher(); err != nil {
		fmt.Printf("warning: could not retire the old upgrade watcher: %v\n", err)
	}

	// The host agent follows the CLI too, and a gateway installed before it
	// existed gets it here. Restarted, not stopped: it only reads the host.
	if err := hostStart(io.Discard); err != nil {
		fmt.Printf("warning: could not start the host agent: %v\n", err)
	}

	tidyAfterUpgrade(runtime)

	fmt.Println("✔  Server upgraded successfully")
	return nil
}

// proxyPortOrDefault is the proxy's loopback port from .env, or 8081.
func proxyPortOrDefault() int {
	if p := envPort("PROXY_PORT"); p > 0 {
		return p
	}
	return 8081
}

// nodePortCIDRs are Headscale's ranges: what a published port may answer on.
// A port reachable from anywhere else is published through a TCP route on the
// gateway, deliberately, rather than by kube-proxy binding every address.
const nodePortCIDRs = "100.64.0.0/10,fd7a:115c:a1e0::/48"

// ownMeshNodePortCIDRs are the ranges on a machine whose mesh is Meshploy's
// own (meshploy0): narrower, because a Tailscale of the machine's own shares
// Tailscale's whole range, and its addresses must not answer for the
// cluster's ports. Headscale hands out addresses from the start of both.
const ownMeshNodePortCIDRs = "100.64.0.0/16,fd7a:115c:a1e0::/96"

// flannelDropin is where install.sh pins flannel to the mesh interface.
var flannelDropin = "/etc/rancher/k3s/config.yaml.d/10-flannel-iface.yaml"

// meshNodePortCIDRs are the ranges for this machine's mesh.
func meshNodePortCIDRs() string {
	if b, err := os.ReadFile(flannelDropin); err == nil && strings.Contains(string(b), "flannel-iface: meshploy0") {
		return ownMeshNodePortCIDRs
	}
	return nodePortCIDRs
}

// restrictNodePorts writes the k3s drop-in that keeps published ports on the
// mesh, and records the ranges in .env so the console can say whether an
// exposed database really is mesh-only.
//
// A no-op once written: the drop-in is compared before anything restarts, so
// every later upgrade passes straight through.
func restrictNodePorts() error {
	dropin := nodePortDropin
	cidrs := meshNodePortCIDRs()
	want := "kube-proxy-arg+:\n  - \"nodeport-addresses=" + cidrs + "\"\n"

	if have, err := os.ReadFile(dropin); err == nil && string(have) == want {
		if readEnvVar("NODEPORT_ADDRESSES") == "" {
			return setEnvVar("NODEPORT_ADDRESSES", cidrs)
		}
		return nil
	}
	// Only a gateway runs the k3s server; a machine without it has no kube-proxy
	// of its own to configure here.
	if _, err := os.Stat(filepath.Dir(filepath.Dir(dropin))); err != nil {
		return nil
	}

	fmt.Println("Keeping published ports on the mesh…")
	if err := os.MkdirAll(filepath.Dir(dropin), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dropin, []byte(want), 0o644); err != nil {
		return err
	}
	if err := setEnvVar("NODEPORT_ADDRESSES", cidrs); err != nil {
		return err
	}
	if err := systemctlRestart("k3s"); err != nil {
		return fmt.Errorf("restart k3s: %w", err)
	}
	fmt.Println("✔  Published ports answer on the mesh only")
	return nil
}

// imageGCWant is the k3s drop-in that starts kubelet's own image cleanup at
// 80% full rather than 85.
func imageGCWant() string {
	return "kubelet-arg+:\n  - \"image-gc-high-threshold=80\"\n  - \"image-gc-low-threshold=70\"\n"
}

// imageAgeWant is the kubelet configuration file that removes, daily, the
// images no container has used for after; empty when the release cannot have
// it. The age is a field of kubelet's configuration with no command-line flag
// (kubelet refuses to start when given one as a flag), so it goes in the
// directory k3s has kubelet read its configuration from. It needs Kubernetes
// 1.30: an earlier kubelet refuses the field without its feature gate.
func imageAgeWant(after, release string) string {
	if k3sMinor(release) < 30 {
		return ""
	}
	return "apiVersion: kubelet.config.k8s.io/v1beta1\nkind: KubeletConfiguration\nimageMaximumGCAge: " + after + "\n"
}

// k3sMinor is the Kubernetes minor of a k3s release such as v1.36.5+k3s1,
// or a large number when it cannot be read, so that a current k3s is assumed.
func k3sMinor(release string) int {
	parts := strings.SplitN(strings.TrimPrefix(release, "v"), ".", 3)
	if len(parts) < 2 || parts[0] != "1" {
		return 99
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil {
		return 99
	}
	return n
}

// imageCleanupAfter is IMAGE_CLEANUP_AFTER from .env: how long an image no
// container uses stays on a node. Default 24h; "off" or "0" leaves kubelet's
// own rule, which waits for the disk to be 85% full.
func imageCleanupAfter() (string, bool) {
	v := strings.TrimSpace(readEnvVar("IMAGE_CLEANUP_AFTER"))
	switch v {
	case "":
		return "24h", true
	case "off", "0":
		return "", false
	}
	if d, err := time.ParseDuration(v); err != nil || d < time.Minute {
		fmt.Printf("warning: IMAGE_CLEANUP_AFTER=%s is not a duration like 24h; using 24h\n", v)
		return "24h", true
	}
	return v, true
}

// cleanImagesDaily writes the kubelet settings for the daily image cleanup,
// or removes them when IMAGE_CLEANUP_AFTER is off, restarting k3s only when a
// file changed. Left alone, a node keeps every image it has ever run until
// its disk is 85% full: each deploy leaves one behind.
func cleanImagesDaily() error {
	if _, err := os.Stat(filepath.Dir(filepath.Dir(imageGCDropin))); err != nil {
		return nil // no k3s on this machine
	}
	after, on := imageCleanupAfter()
	var flags, age string
	if on {
		flags, age = imageGCWant(), imageAgeWant(after, k3sRelease())
	}
	changed := false
	for _, f := range []struct{ path, want string }{{imageGCDropin, flags}, {imageAgeConf, age}} {
		c, err := keepFile(f.path, f.want)
		if err != nil {
			return err
		}
		changed = changed || c
	}
	if !changed {
		return nil
	}
	if err := systemctlRestart("k3s"); err != nil {
		return fmt.Errorf("restart k3s: %w", err)
	}
	switch {
	case !on:
		fmt.Println("✔  Daily image cleanup off: images stay until the disk is 85% full")
	case age == "":
		fmt.Println("✔  Images are cleaned from 80% full; removing them by age needs Kubernetes 1.30")
	default:
		fmt.Printf("✔  Images no app uses are removed after %s\n", after)
	}
	return nil
}

// keepFile makes path hold want, or removes it when want is empty, and says
// whether it changed anything.
func keepFile(path, want string) (bool, error) {
	have, err := os.ReadFile(path)
	if want == "" {
		if err != nil {
			return false, nil
		}
		return true, os.Remove(path)
	}
	if err == nil && string(have) == want {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, []byte(want), 0o644)
}

// restrictEnvFile makes .env readable by its owner alone. It holds every secret
// of the install, and earlier installers left it readable by every user on the
// host; an upgrade is the moment every server passes through.
func restrictEnvFile() {
	path := filepath.Join(meshployInstDir, ".env")
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm()&0o077 == 0 {
		return
	}
	if err := os.Chmod(path, 0o600); err != nil {
		fmt.Printf("warning: could not make %s private: %v\n", path, err)
		return
	}
	fmt.Printf("✔  Made %s readable by its owner only; it was readable by every user\n", path)
}

// putBackBeforeRestart undoes the configuration changes after a failure that
// came before any service restarted, so the running stack never saw them.
func putBackBeforeRestart(snap *configSnapshot, cause error) error {
	if err := snap.restore(meshployInstDir); err != nil {
		return fmt.Errorf("%w\nPutting the configuration back failed too: %v\nThe previous files are in %s", cause, err, snap.dir)
	}
	return fmt.Errorf("%w\nNothing was restarted, and the configuration is as it was", cause)
}

// rollBack returns the stack to the version it ran before the upgrade: the
// saved files, the recorded images, and a restart on them.
func rollBack(ctx context.Context, runtime string, snap *configSnapshot, images []imageRef, cause error, disabled bool) error {
	if disabled {
		return fmt.Errorf("%w\nLeft as it is (--no-rollback). The files the upgrade replaced are in %s", cause, snap.dir)
	}
	fmt.Printf("\n✘  %v\nRolling back to the previous version…\n", cause)

	var errs []error
	if err := snap.restore(meshployInstDir); err != nil {
		errs = append(errs, err)
	}
	if images == nil {
		fmt.Println("warning: the running images were not recorded, so the new ones stay")
	}
	for _, im := range images {
		if err := runtimeExec(runtime, "tag", im.id, im.ref); err != nil {
			errs = append(errs, fmt.Errorf("retag %s: %w", im.ref, err))
		}
	}
	// Recreated in full rather than left to up -d: Caddy and CoreDNS mount
	// single files, and only a new container sees the restored ones.
	if err := composeRun(runtime, "up", "-d", "--remove-orphans", "--force-recreate"); err != nil {
		errs = append(errs, fmt.Errorf("compose up: %w", err))
	}
	if len(errs) == 0 {
		if err := verifyStack(ctx); err != nil {
			errs = append(errs, fmt.Errorf("still not healthy on the previous version: %w", err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("upgrade failed: %v\nThe rollback did not complete either: %v\nThe files the upgrade replaced are in %s", cause, errors.Join(errs...), snap.dir)
	}
	fmt.Println("✔  Rolled back: the server is running the previous version again")
	fmt.Println("   Database migrations the new version ran are not undone.")
	return fmt.Errorf("upgrade failed and was rolled back: %w", cause)
}

// configSnapshot records the live files an upgrade replaces, so they can be put
// back. Copies go in dir; files the upgrade adds are remembered so a rollback
// removes them.
type configSnapshot struct {
	dir     string
	saved   []string
	created []string
	seen    map[string]bool
}

func newConfigSnapshot(dir string) (*configSnapshot, error) {
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &configSnapshot{dir: dir, seen: map[string]bool{}}, nil
}

// save records the live file at rel before its first change. Later calls for
// the same path keep the first copy, which is the pre-upgrade one.
func (s *configSnapshot) save(live, rel string) error {
	if s.seen[rel] {
		return nil
	}
	src := filepath.Join(live, rel)
	fi, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		s.seen[rel] = true
		s.created = append(s.created, rel)
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", src)
	}
	dst := filepath.Join(s.dir, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := copyFileKeepMode(src, dst); err != nil {
		return err
	}
	s.seen[rel] = true
	s.saved = append(s.saved, rel)
	return nil
}

// restore puts every saved file back and removes the ones the upgrade added.
// It carries on past a failure so one bad file does not strand the rest.
func (s *configSnapshot) restore(live string) error {
	var errs []error
	for _, rel := range s.saved {
		if err := copyFileKeepMode(filepath.Join(s.dir, rel), filepath.Join(live, rel)); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", rel, err))
		}
	}
	for _, rel := range s.created {
		if err := os.Remove(filepath.Join(live, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove %s: %w", rel, err))
		}
	}
	return errors.Join(errs...)
}

// installStaged copies the release from staged over the live directory,
// saving each file it replaces into snap first. Files are replaced, not
// rewritten in place, which is what the tar extraction this replaces did.
func installStaged(staged, live string, snap *configSnapshot) error {
	return filepath.WalkDir(staged, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(staged, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if isProtectedUpgradePath(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		dst := filepath.Join(live, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("the release contains %s, which is not a regular file", rel)
		}
		if err := snap.save(live, rel); err != nil {
			return err
		}
		return copyFileKeepMode(path, dst)
	})
}

func isProtectedUpgradePath(rel string) bool {
	for _, p := range protectedUpgradePaths {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

// copyFileKeepMode replaces dst with a copy of src, keeping src's permissions.
func copyFileKeepMode(src, dst string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeFileAtomic(dst, data, fi.Mode().Perm())
}

// imageRef is an image a running service uses: the name compose asked for,
// and the image that name pointed at when the upgrade started.
type imageRef struct{ ref, id string }

// recordRunningImages notes which image every running service uses, so a
// rollback can point each name back at it after the pull has moved it on.
func recordRunningImages(runtime string) ([]imageRef, error) {
	out, err := runtimeOutput(meshployInstDir, runtime, "compose", "ps", "-q")
	if err != nil {
		return nil, fmt.Errorf("compose ps: %w", err)
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return []imageRef{}, nil
	}
	args := append([]string{"inspect", "--format", "{{.Config.Image}}|{{.Image}}"}, ids...)
	out, err = runtimeOutput(meshployInstDir, runtime, args...)
	if err != nil {
		return nil, fmt.Errorf("inspect: %w", err)
	}
	images := []imageRef{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		ref, id, ok := strings.Cut(strings.TrimSpace(line), "|")
		if ok && ref != "" && id != "" {
			images = append(images, imageRef{ref: ref, id: id})
		}
	}
	return images, nil
}

// stackCheck is one service to probe after a restart.
type stackCheck struct {
	name string
	url  string
	host string // Host header, for a service that routes on it
	api  bool   // must report {"status":"ok"}; the others only have to answer
}

// stackChecks are the ports docker-compose publishes on the gateway itself. An
// HTTP answer from the console, proxy or Caddy means the process is up with its
// configuration loaded: the proxy answers 404 for a host it has no route for,
// and Caddy 308 to HTTPS. A crashed container does not answer at all.
func stackChecks() []stackCheck {
	if isEdgeInstall() {
		// The API and console run where the platform does.
		return []stackCheck{
			{name: "proxy", url: "http://127.0.0.1:" + strconv.Itoa(proxyPortOrDefault()) + "/"},
			{name: "Caddy", url: "http://127.0.0.1:80/"},
		}
	}
	host := ""
	if d := readEnvVar("DOMAIN"); d != "" {
		host = "console." + d
	}
	return []stackCheck{
		{name: "API", url: localAPI + "/health", api: true},
		{name: "console", url: "http://127.0.0.1:5173/"},
		{name: "proxy", url: "http://127.0.0.1:" + strconv.Itoa(proxyPortOrDefault()) + "/"},
		{name: "Caddy", url: "http://127.0.0.1:80/", host: host},
	}
}

// waitForHealthyStack polls every check until all pass or timeout runs out.
// Connection errors are expected while containers start, so only the state at
// the deadline is reported.
func waitForHealthyStack(ctx context.Context, checks []stackCheck, timeout time.Duration) error {
	c := &http.Client{
		Timeout: 5 * time.Second,
		// A redirect is an answer; following Caddy's to HTTPS would test TLS,
		// which is not what this is checking.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	deadline := time.Now().Add(timeout)
	pending := checks
	for {
		var still []stackCheck
		var why []string
		for _, ch := range pending {
			if reason := probeStackCheck(ctx, c, ch); reason != "" {
				still = append(still, ch)
				why = append(why, ch.name+": "+reason)
			}
		}
		if len(still) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not answering %s after the restart: %s", timeout, strings.Join(why, "; "))
		}
		pending = still
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(upgradeHealthInterval):
		}
	}
}

// probeStackCheck returns "" when the check passes, and otherwise why not.
func probeStackCheck(ctx context.Context, c *http.Client, ch stackCheck) string {
	if ch.api {
		return apiHealth(ctx, c, ch.url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ch.url, nil)
	if err != nil {
		return err.Error()
	}
	if ch.host != "" {
		req.Host = ch.host
	}
	resp, err := c.Do(req)
	if err != nil {
		return err.Error()
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return ""
}

// parseEnvFile reads KEY=VALUE lines from an env file and returns the requested keys.
func parseEnvFile(path string, keys ...string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	want := make(map[string]bool, len(keys))
	for _, k := range keys {
		want[k] = true
	}

	result := make(map[string]string, len(keys))
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !want[k] {
			continue
		}
		result[k] = v
	}

	for _, k := range keys {
		if _, ok := result[k]; !ok {
			return nil, fmt.Errorf("%s not found in %s", k, path)
		}
	}
	return result, scanner.Err()
}

func resolveUpgradeRef(pat string, edge bool) (string, error) {
	if edge {
		return "main", nil
	}
	if pat == "" {
		// The site sends /releases/latest to /releases/tag/<tag>.
		if resp, err := (&http.Client{Timeout: 15 * time.Second}).Head(fmt.Sprintf("%s/%s/releases/latest", githubWeb, meshployRepo)); err == nil {
			resp.Body.Close()
			if _, tag, ok := strings.Cut(resp.Request.URL.Path, "/releases/tag/"); ok {
				return tag, nil
			}
		}
	}
	url := fmt.Sprintf("%s/repos/%s/releases/latest", githubAPI, meshployRepo)
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	if pat != "" {
		req.Header.Set("Authorization", "token "+pat)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("GitHub API %d: %s", resp.StatusCode, string(b))
	}
	var release struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return "", fmt.Errorf("parse release: %w", err)
	}
	if release.TagName == "" {
		return "", fmt.Errorf("no release found")
	}
	return release.TagName, nil
}

// downloadDeployTarball extracts the release's deploy/ directory into dest.
func downloadDeployTarball(pat, ref, dest string) error {
	tarURL := fmt.Sprintf("%s/%s/archive/%s.tar.gz", githubWeb, meshployRepo, ref)
	if pat != "" {
		tarURL = fmt.Sprintf("%s/repos/%s/tarball/%s", githubAPI, meshployRepo, ref)
	}

	// Files the server owns, or generates for itself - never overwrite. Kept
	// in step with protectedUpgradePaths, which installStaged checks again.
	protected := []string{
		"*/deploy/.env",
		"*/deploy/caddy/Caddyfile",
		"*/deploy/caddy/conf.d",
		"*/deploy/coredns/Corefile",
		"*/deploy/coredns/zones",
		"*/deploy/headscale/config/config.yaml",
		"*/deploy/headscale/data",
	}

	curlArgs := []string{"-fsSL"}
	if pat != "" {
		curlArgs = append(curlArgs, "-H", "Authorization: token "+pat)
	}
	curlArgs = append(curlArgs, tarURL)

	tarArgs := []string{"-xz", "--strip-components=2", "-C", dest, "--wildcards", "*/deploy"}
	for _, p := range protected {
		tarArgs = append(tarArgs, "--exclude="+p)
	}

	curl := exec.Command("curl", curlArgs...)
	tar := exec.Command("tar", tarArgs...)
	tar.Stdout = os.Stdout
	tar.Stderr = os.Stderr

	pr, pw := io.Pipe()
	curl.Stdout = pw
	curl.Stderr = os.Stderr
	tar.Stdin = pr

	if err := curl.Start(); err != nil {
		return fmt.Errorf("start curl: %w", err)
	}
	if err := tar.Start(); err != nil {
		return fmt.Errorf("start tar: %w", err)
	}

	curlErr := curl.Wait()
	pw.Close()
	tarErr := tar.Wait()

	if curlErr != nil {
		return fmt.Errorf("download tarball: %w", curlErr)
	}
	if tarErr != nil {
		return fmt.Errorf("extract tarball: %w", tarErr)
	}
	return nil
}

// syncEnvChannel sets MESHPLOY_CHANNEL in /opt/meshploy/.env, updating the
// existing value if present or appending if missing.
func syncEnvChannel(channel string) error {
	return setEnvVar("MESHPLOY_CHANNEL", channel)
}

// setEnvVar rewrites KEY=value in /opt/meshploy/.env, appending it when absent.
//
// .env is the only configuration that survives an upgrade - the deploy tarball
// overwrites everything else in that directory - so it is where a setting that
// must outlive `server-upgrade` belongs.
func setEnvVar(key, value string) error {
	envFile := meshployInstDir + "/.env"
	data, err := os.ReadFile(envFile)
	if err != nil {
		return err
	}
	line := key + "=" + value
	content := string(data)
	if strings.Contains(content, key+"=") {
		lines := strings.Split(content, "\n")
		for i, l := range lines {
			if strings.HasPrefix(l, key+"=") {
				lines[i] = line
			}
		}
		content = strings.Join(lines, "\n")
	} else {
		content = strings.TrimRight(content, "\n") + "\n" + line + "\n"
	}
	return os.WriteFile(envFile, []byte(content), 0600)
}

// unsetEnvVar removes KEY= from /opt/meshploy/.env, for a setting whose
// absence is what compose's default means.
func unsetEnvVar(key string) error {
	envFile := meshployInstDir + "/.env"
	data, err := os.ReadFile(envFile)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	kept := lines[:0]
	for _, l := range lines {
		if !strings.HasPrefix(l, key+"=") {
			kept = append(kept, l)
		}
	}
	return os.WriteFile(envFile, []byte(strings.Join(kept, "\n")), 0600)
}

// readEnvVar returns one value from /opt/meshploy/.env, or "" if unset.
// composeEnv is this process's environment, with the compose file the
// install's .env names (COMPOSE_FILE): an edge runs docker-compose.edge.yml.
// Passed on rather than left to the runtime, which does not always read it
// from .env itself.
func composeEnv(dir string) []string {
	env := os.Environ()
	if os.Getenv("COMPOSE_FILE") != "" {
		return env
	}
	vars, err := parseEnvFile(filepath.Join(dir, ".env"), "COMPOSE_FILE")
	if err != nil || vars["COMPOSE_FILE"] == "" {
		return env
	}
	return append(env, "COMPOSE_FILE="+vars["COMPOSE_FILE"])
}

// composeFile is the compose file the stack in dir runs: the one .env names
// (an edge's), or the gateway's.
func composeFile(dir string) string {
	if vars, err := parseEnvFile(filepath.Join(dir, ".env"), "COMPOSE_FILE"); err == nil && vars["COMPOSE_FILE"] != "" {
		return filepath.Join(dir, vars["COMPOSE_FILE"])
	}
	return filepath.Join(dir, "docker-compose.yml")
}

// isEdgeInstall reports whether this server is the edge of a cluster whose
// platform runs on another machine (MESHPLOY_INSTALL=edge in .env).
func isEdgeInstall() bool { return readEnvVar("MESHPLOY_INSTALL") == "edge" }

func readEnvVar(key string) string {
	vars, err := parseEnvFile(meshployInstDir+"/.env", key)
	if err != nil {
		return ""
	}
	return vars[key]
}

// detectContainerRuntime is the runtime install.sh recorded in .env, or podman
// when it is on PATH and nothing was recorded.
func detectContainerRuntime() string {
	if rt := readEnvVar("CONTAINER_RUNTIME"); rt != "" {
		return rt
	}
	if _, err := lookPath("podman"); err == nil {
		return "podman"
	}
	return "docker"
}

// pullStackImages pulls every image the stack runs, before anything restarts.
//
// With Docker, compose does it and reports a failed pull as a failure. With
// Podman it cannot be trusted to: podman-compose's pull takes no --quiet, and
// reports success when a pull fails, which would carry an upgrade on to a
// restart onto the old images and a health check that passes on them. So on
// Podman each image in the compose file is pulled with podman itself.
func pullStackImages(dir, runtime string) error {
	if runtime != "podman" {
		if err := composeExec(dir, runtime, "pull", "--quiet"); err != nil {
			return fmt.Errorf("compose pull: %w", err)
		}
		return nil
	}
	images, err := composeImages(composeFile(dir))
	if err != nil {
		return err
	}
	for _, image := range images {
		if err := runtimeExec(runtime, "pull", "--quiet", image); err != nil {
			return fmt.Errorf("pull %s: %w", image, err)
		}
	}
	return nil
}

// restartArgs brings the stack up on the images just pulled. Docker Compose
// recreates a container whose image changed; podman-compose keeps it, so on
// Podman every container is recreated, or the upgrade would keep running the
// old images.
func restartArgs(runtime string) []string {
	args := []string{"up", "-d", "--remove-orphans"}
	if runtime == "podman" {
		args = append(args, "--force-recreate")
	}
	return args
}

// composeImages lists the images a compose file names, with ${VAR} and
// ${VAR:-default} resolved from .env the way compose resolves them. A line
// scan rather than a YAML parser: the file is Meshploy's own, one `image:` per
// service.
func composeImages(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var images []string
	for _, line := range strings.Split(string(data), "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "image:")
		if !ok {
			continue
		}
		if image := expandComposeVars(strings.Trim(strings.TrimSpace(v), `"'`)); image != "" {
			images = append(images, image)
		}
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("%s names no images", path)
	}
	return images, nil
}

// composeVar matches ${NAME} and ${NAME:-default}.
var composeVar = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

func expandComposeVars(s string) string {
	return composeVar.ReplaceAllStringFunc(s, func(m string) string {
		parts := composeVar.FindStringSubmatch(m)
		if v := readEnvVar(parts[1]); v != "" {
			return v
		}
		return parts[2]
	})
}

func composeRun(runtime string, args ...string) error {
	return composeExec(meshployInstDir, runtime, args...)
}

func init() {
	serverUpgradeCmd.Flags().String("token", "", "GitHub personal access token for private repo (or set GITHUB_PAT env var)")
	serverUpgradeCmd.Flags().Bool("edge", false, "Sync from main branch and pull edge images instead of latest stable")
	serverUpgradeCmd.Flags().Bool("no-sync", false, "Skip config download — only substitute Corefile, pull images, and restart")
	serverUpgradeCmd.Flags().Bool("no-rollback", false, "On failure, leave the server as it is for inspection instead of putting the previous version back")
	serverUpgradeCmd.Flags().Bool("ee", false, "Switch this install to the Enterprise images, API and console (requires an active licence)")
	serverUpgradeCmd.Flags().String("from", "", "Upgrade from a local build's bundle (made by scripts/ship.sh) instead of GitHub; the server then runs on the local channel until an ordinary upgrade")
	serverUpgradeCmd.Flags().String("ee-image", "", "Enterprise API image to use; defaults to the one the licence grants. The console image pairs with it by name")
	rootCmd.AddCommand(serverUpgradeCmd)
}

// servicesToRecreate names the compose services whose generated configuration
// an apply changed, in the order they are safest to bring back: DNS first,
// then the mesh control plane, then the edge that fronts both.
func servicesToRecreate(changes []edgeconfig.Change) []string {
	var coredns, headscale, caddy bool
	for _, c := range changes {
		switch {
		case strings.HasPrefix(c.Path, "coredns/"):
			coredns = true
		case c.Path == edgeconfig.HeadscaleConfig:
			headscale = true
		case strings.HasPrefix(c.Path, "caddy/"):
			caddy = true
		}
	}
	var out []string
	if coredns {
		out = append(out, "coredns")
	}
	if headscale {
		out = append(out, "headscale")
	}
	if caddy {
		out = append(out, "caddy")
	}
	return out
}
