package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/meshploy/apps/cli/internal/edgeconfig"
	"github.com/meshploy/packages/hostagent"
	"github.com/spf13/cobra"
)

// `meshploy domain apply` generates the gateway's Caddy and CoreDNS
// configuration from the edge snapshot and puts it in place.
//
// It replaces a scheme where that configuration was a set of files shipped in
// the deploy tarball and edited in place, which could express only one DNS mode
// for the whole server. Here the files are output: nothing is edited, so
// nothing needs restoring, and two base domains can be arranged differently.
//
// The snapshot is a file rather than a query because this runs where no
// database is reachable - at install, before Postgres exists, and during
// `server-upgrade`, while it is restarting.

var domainCmd = &cobra.Command{
	Use:   "domain",
	Short: "The base domains this gateway serves",
}

var (
	domainApplyFromEnv  bool
	domainApplyDryRun   bool
	domainApplyForce    bool
	domainApplyNoReload bool
)

var domainApplyCmd = &cobra.Command{
	Use:   "apply",
	Short: "Generate and install this gateway's Caddy and CoreDNS configuration",
	Long: `Renders the Caddyfile, the CoreDNS Corefile and one set of zone files per
base domain from the edge snapshot, and installs them when they differ from
what is already there.

An apply that finds nothing to do does nothing: the edge is not reloaded, so
this is safe to run on every start and after every upgrade. With --force it
reloads Caddy anyway, which is how a change under caddy/conf.d takes effect.

With --from-env the snapshot is built from DOMAIN, DNS_MODE, PUBLIC_IP and
MESH_IP in .env and written before rendering. That is the install-time path,
when there is one domain and no database to have recorded a second.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if os.Getuid() != 0 {
			return errors.New("domain apply requires root - re-run with sudo")
		}
		return runDomainApply(cmd.OutOrStdout())
	},
}

// envPort reads a port from the install's .env; 0 when absent or not a number,
// which leaves the default.
func envPort(key string) int {
	n, err := strconv.Atoi(strings.TrimSpace(readEnvVar(key)))
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

// Seams replaced by tests.
var (
	validateCaddyfile = validateCaddyfileWithCaddy
	reloadEdge        = reloadEdgeWithCompose
)

func runDomainApply(out io.Writer) error {
	snap, err := loadEdgeSnapshot()
	if err != nil {
		return err
	}
	creds, err := dnsSetupCredentials()
	if err != nil {
		return err
	}
	if err := applyEdgeSnapshot(out, *snap, creds, domainApplyDryRun, !domainApplyNoReload); err != nil {
		return err
	}
	if domainApplyFromEnv && !domainApplyDryRun && creds == nil {
		// Left by an install that was since given another domain or DNS mode:
		// a token nothing will read.
		return hostagent.RemoveDNSSetup(hostDir)
	}
	return nil
}

// applyEdgeSnapshot renders a snapshot, installs what differs and puts it in
// service. The one path: the command, `server-upgrade` and the host agent all
// come through here, so a gateway's edge is only ever changed one way.
//
// creds are DNS provider tokens the API handed over with the snapshot; nil
// keeps the ones already on the host.
func applyEdgeSnapshot(out io.Writer, snap hostagent.EdgeSnapshot, creds hostagent.DNSCredentials, dryRun, reload bool) error {
	_, err := applyEdgeSnapshotChanges(out, snap, creds, dryRun, reload)
	return err
}

// applyEdgeSnapshotChanges is applyEdgeSnapshot, also returning what it wrote,
// for a caller that restarts the services itself and needs to know which.
func applyEdgeSnapshotChanges(out io.Writer, snap hostagent.EdgeSnapshot, creds hostagent.DNSCredentials, dryRun, reload bool) ([]edgeconfig.Change, error) {
	// The loopback ports are this host's, recorded by install.sh in .env.
	if snap.ProxyPort == 0 {
		snap.ProxyPort = envPort("PROXY_PORT")
	}
	if snap.HeadscalePort == 0 {
		snap.HeadscalePort = envPort("HEADSCALE_HOST_PORT")
	}
	if snap.ACMEEmail == "" {
		snap.ACMEEmail = strings.TrimSpace(readEnvVar("ACME_EMAIL"))
	}
	// The relay mode is .env's whatever the snapshot says, as the published
	// STUN port is: both are set up on this host, and a relay advertised
	// without its port, or the port open with no relay, serves nobody. The API
	// reads the same file, so the two agree once it has restarted.
	relay, err := hostagent.EdgeRelayFrom(readEnvVar)
	if err != nil {
		return nil, fmt.Errorf("%s/.env: %w", meshployInstDir, err)
	}
	snap.Relay = relay
	files, err := edgeconfig.Render(snap)
	if err != nil {
		return nil, err
	}
	changes, err := edgeconfig.Plan(files, meshployInstDir)
	if err != nil {
		return nil, err
	}
	if dryRun {
		for _, c := range changes {
			fmt.Fprintf(out, "  %s\n", c)
		}
		fmt.Fprintf(out, "\n%d change(s). Nothing written: --dry-run.\n", len(changes))
		return changes, nil
	}
	// The tokens first: validation provisions the DNS modules, which read them.
	secretsChanged, err := edgeconfig.InstallSecrets(snap, creds, meshployInstDir)
	if err != nil {
		return nil, err
	}
	if secretsChanged {
		fmt.Fprintln(out, "✔  DNS provider token(s) written")
	}
	// Read before anything is written, so a failed reload can put it back.
	prevSTUN := strings.TrimSpace(readEnvVar("STUN_BIND"))
	if len(changes) == 0 && !secretsChanged && !domainApplyForce {
		stunChanged, err := syncSTUNBind(out, snap)
		if err != nil {
			return nil, err
		}
		if stunChanged && reload {
			if err := reloadEdge([]edgeconfig.Change{stunBindChange}); err != nil {
				err = fmt.Errorf("headscale did not come up on its new STUN port: %w", err)
				return nil, putSTUNBack(out, prevSTUN, err)
			}
			fmt.Fprintln(out, "✔  Headscale brought up on its new STUN port")
			return nil, edgeconfig.RemoveStaleSecrets(snap, meshployInstDir)
		}
		fmt.Fprintln(out, "Edge configuration is already what it should be. Nothing to do.")
		return nil, edgeconfig.RemoveStaleSecrets(snap, meshployInstDir)
	}
	for _, c := range changes {
		fmt.Fprintf(out, "  %s\n", c)
	}

	// Asked before anything is written, because a Caddyfile Caddy will not
	// accept takes the gateway off the internet, and the person who ran this is
	// most likely reaching it over that same gateway.
	if err := validateCaddyfile(files["caddy/Caddyfile"]); err != nil {
		return nil, fmt.Errorf("the generated Caddyfile was rejected, nothing was changed: %s",
			edgeconfig.Redact(err.Error(), creds, meshployInstDir))
	}
	fmt.Fprintln(out, "✔  Caddy accepts the generated configuration")

	if err := edgeconfig.Install(changes, meshployInstDir); err != nil {
		return nil, err
	}
	fmt.Fprintf(out, "✔  %d file(s) written\n", len(changes))
	// After the files, so a configuration Caddy refused leaves the port as
	// it was too.
	stunChanged, err := syncSTUNBind(out, snap)
	if err != nil {
		return nil, err
	}

	if !reload {
		fmt.Fprintln(out, "   Not reloading: the caller starts the edge itself.")
		return changes, edgeconfig.RemoveStaleSecrets(snap, meshployInstDir)
	}
	// A forced apply with nothing to write is how an edit under caddy/conf.d,
	// which no render produces, reaches Caddy: it reloads Caddy as if the
	// Caddyfile had changed. So is a changed token, which Caddy reads only
	// when it loads its configuration. Caddy keeps its running configuration
	// when the new one fails, so there is nothing to put back.
	if len(changes) == 0 {
		forced := []edgeconfig.Change{{Path: "caddy/Caddyfile", Action: edgeconfig.ActionUpdate}}
		if stunChanged {
			forced = append(forced, stunBindChange)
		}
		if err := reloadEdge(forced); err != nil {
			err = fmt.Errorf("caddy did not reload, and keeps serving its previous configuration: %s",
				edgeconfig.Redact(err.Error(), creds, meshployInstDir))
			if stunChanged {
				return nil, putSTUNBack(out, prevSTUN, err)
			}
			return nil, err
		}
		fmt.Fprintln(out, "✔  Caddy reloaded")
		return nil, edgeconfig.RemoveStaleSecrets(snap, meshployInstDir)
	}
	reloadChanges := changes
	if secretsChanged && !touchesCaddy(changes) {
		reloadChanges = append(reloadChanges, edgeconfig.Change{Path: "caddy/Caddyfile", Action: edgeconfig.ActionUpdate})
	}
	if stunChanged {
		reloadChanges = append(reloadChanges, stunBindChange)
	}
	if err := reloadEdge(reloadChanges); err != nil {
		err = errors.New(edgeconfig.Redact(err.Error(), creds, meshployInstDir))
		fmt.Fprintf(out, "!  the edge did not come up: %v\n", err)
		if rerr := edgeconfig.Restore(meshployInstDir); rerr != nil {
			return nil, fmt.Errorf("the edge did not come up (%w) and the previous configuration could not be put back: %v", err, rerr)
		}
		if stunChanged {
			if rerr := restoreEnvVar("STUN_BIND", prevSTUN); rerr != nil {
				return nil, fmt.Errorf("the edge did not come up (%w) and the previous STUN port could not be put back: %v", err, rerr)
			}
		}
		// The same services the failed change reached, back on the old files.
		if rerr := reloadEdge(reloadChanges); rerr != nil {
			return nil, fmt.Errorf("the edge did not come up (%w); the previous configuration is back on disk but did not start either: %v", err, rerr)
		}
		return nil, fmt.Errorf("the edge did not come up, so the previous configuration was put back: %w", err)
	}
	fmt.Fprintln(out, "✔  Edge reloaded")
	return changes, edgeconfig.RemoveStaleSecrets(snap, meshployInstDir)
}

// touchesCaddy reports whether any change is one Caddy is reloaded for.
func touchesCaddy(changes []edgeconfig.Change) bool {
	for _, c := range changes {
		if strings.HasPrefix(c.Path, "caddy/") {
			return true
		}
	}
	return false
}

// applyEdgeConfigFromEnv renders and installs without touching the edge, for a
// caller that restarts it itself. `server-upgrade` uses it: the edge
// configuration ships as code in this binary rather than as a file in the
// tarball, so a template change in a release reaches a server only by being
// rendered on upgrade.
//
// It renders from the installed snapshot when there is one, and seeds from .env
// only when there is not. Once the console has moved the primary or switched a
// domain's DNS mode, .env is stale - it records what the installer was told -
// and merging it on every upgrade would quietly undo those choices.
func applyEdgeConfigFromEnv(out io.Writer) ([]edgeconfig.Change, error) {
	prevFromEnv, prevNoReload, prevDry, prevForce := domainApplyFromEnv, domainApplyNoReload, domainApplyDryRun, domainApplyForce
	_, statErr := hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	domainApplyFromEnv, domainApplyNoReload, domainApplyDryRun, domainApplyForce = statErr != nil, true, false, false
	defer func() {
		domainApplyFromEnv, domainApplyNoReload, domainApplyDryRun, domainApplyForce = prevFromEnv, prevNoReload, prevDry, prevForce
	}()
	snap, err := loadEdgeSnapshot()
	if err != nil {
		return nil, err
	}
	creds, err := dnsSetupCredentials()
	if err != nil {
		return nil, err
	}
	return applyEdgeSnapshotChanges(out, *snap, creds, false, false)
}

// loadEdgeSnapshot decides what to render from.
//
// Without --from-env the snapshot is taken as written: that is the path the API
// will use, where the set of domains is the database's to decide.
//
// With --from-env, .env's DOMAIN and DNS_MODE are merged in as the primary and
// the result is saved. Merged, not written over: an installer re-run on a
// gateway that has since added base domains must not silently stop serving
// them. .env is authoritative for which domain is primary, because it is the
// name the installer wrote and the one Headscale and the console are reached
// on; it says nothing about the others, so they are kept.
func loadEdgeSnapshot() (*hostagent.EdgeSnapshot, error) {
	existing, err := hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if !domainApplyFromEnv {
		if existing == nil {
			return nil, fmt.Errorf("no edge snapshot at %s - run with --from-env to write the first one from .env",
				filepath.Join(hostDir, hostagent.EdgeSnapshotFile))
		}
		return existing, nil
	}
	snap, err := mergeEnvIntoSnapshot(existing)
	if err != nil {
		return nil, err
	}
	if err := hostagent.WriteEdgeSnapshot(hostDir, *snap); err != nil {
		return nil, fmt.Errorf("write the edge snapshot: %w", err)
	}
	return snap, nil
}

// mergeEnvIntoSnapshot makes .env's domain the primary, keeping every other
// base domain the snapshot already had.
func mergeEnvIntoSnapshot(existing *hostagent.EdgeSnapshot) (*hostagent.EdgeSnapshot, error) {
	name := strings.TrimSpace(readEnvVar("DOMAIN"))
	if name == "" {
		return nil, fmt.Errorf("no DOMAIN in %s/.env", meshployInstDir)
	}
	mode := strings.TrimSpace(readEnvVar("DNS_MODE"))
	if mode == "" {
		// An install that recorded no mode predates the choice, and delegation
		// is what those gateways are running.
		mode = hostagent.EdgeDNSDelegation
	}
	meshIP := strings.TrimSpace(readEnvVar("MESH_IP"))
	if meshIP == "" {
		meshIP = "100.64.0.1"
	}

	publicIP := strings.TrimSpace(readEnvVar("PUBLIC_IP"))

	// The provider the installer was given, until the API has it. From then on
	// the snapshot already names it.
	setup, err := hostagent.ReadDNSSetup(hostDir, name)
	if err != nil {
		return nil, err
	}
	var provider *hostagent.EdgeDNSProvider
	if setup != nil && mode == hostagent.EdgeDNSOnDemand {
		provider = &hostagent.EdgeDNSProvider{ID: setup.ProviderID, Kind: setup.Kind}
	}

	// A domain the snapshot already knows is not moved to primary. The console
	// may have moved the primary since the install, and .env - which records
	// only what the installer was told - would otherwise move it back. The
	// installer's choice of DNS mode for that domain still applies: re-running
	// it with a new mode is how a mode is changed from the terminal.
	if existing != nil {
		for i := range existing.Domains {
			if existing.Domains[i].BaseDomain != name {
				continue
			}
			snap := *existing
			snap.Domains = append([]hostagent.EdgeDomain(nil), existing.Domains...)
			snap.Domains[i].DNSMode = mode
			if setup != nil {
				snap.Domains[i].DNSProvider = provider
			}
			if publicIP != "" {
				snap.PublicIP = publicIP
			}
			snap.MeshIP = meshIP
			if snap.MeshDomain == "" {
				snap.MeshDomain = existing.MeshDomainOrDefault()
			}
			snap.WrittenAt = time.Now().UTC()
			withLAN(&snap)
			if err := snap.Validate(); err != nil {
				return nil, fmt.Errorf("%s/.env does not describe a gateway that can be served: %w", meshployInstDir, err)
			}
			return &snap, nil
		}
	}

	snap := hostagent.EdgeSnapshot{
		PublicIP:  publicIP,
		MeshIP:    meshIP,
		WrittenAt: time.Now().UTC(),
		// The mesh domain nodes are named under is fixed at install. An
		// installer re-run with a new DOMAIN moves the primary, not the node
		// names.
		MeshDomain: "mesh." + name,
		Domains: []hostagent.EdgeDomain{{
			BaseDomain:        name,
			InternalSubdomain: "internal",
			DNSMode:           mode,
			Primary:           true,
			DNSProvider:       provider,
		}},
	}
	if existing != nil {
		snap.MeshDomain = existing.MeshDomainOrDefault()
		for _, d := range existing.Domains {
			// The old primary keeps serving the platform's names: its console
			// may be the one in use, and workers joined through its headscale.
			if d.Primary {
				d.ServesPlatform = true
			}
			d.Primary = false
			snap.Domains = append(snap.Domains, d)
		}
	}
	withLAN(&snap)
	if err := snap.Validate(); err != nil {
		return nil, fmt.Errorf("%s/.env does not describe a gateway that can be served: %w", meshployInstDir, err)
	}
	return &snap, nil
}

// withLAN gives a snapshot with a local domain the LAN entry .env records,
// and takes it from one without: the edge serves the LAN entry exactly while
// a domain is local.
func withLAN(snap *hostagent.EdgeSnapshot) {
	snap.LAN = nil
	if snap.HasLocal() {
		snap.LAN = hostagent.EdgeLANFrom(readEnvVar)
	}
}

// validateCaddyfileWithCaddy asks Caddy itself whether it would accept the
// configuration, in a throwaway container from the image this gateway runs.
//
// The directory is mounted where the running Caddy has it, /etc/caddy, because
// validating provisions the DNS modules, and they read their tokens by the
// path Caddy sees: anywhere else the token is missing and a good
// configuration is refused.
//
// Staged beside the real Caddyfile rather than somewhere temporary, because
// `import conf.d/*.caddy` resolves relative to the config file: validating
// anywhere else would not read what the operator added, and would pass a
// configuration that then fails on reload.
func validateCaddyfileWithCaddy(rendered string) error {
	staged := filepath.Join(meshployInstDir, filepath.FromSlash(edgeconfig.StagedCaddyfile))
	if err := os.MkdirAll(filepath.Dir(staged), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(staged, []byte(rendered), 0o644); err != nil {
		return err
	}
	defer os.Remove(staged)

	runtime := detectContainerRuntime()
	channel := readEnvVar("MESHPLOY_CHANNEL")
	if channel == "" {
		channel = "latest"
	}
	c := exec.Command(runtime, "run", "--rm",
		"-v", filepath.Join(meshployInstDir, "caddy")+":/etc/caddy:ro,z",
		"ghcr.io/meshploy/caddy:"+channel,
		"caddy", "validate", "--config", "/etc/caddy/"+filepath.Base(staged), "--adapter", "caddyfile")
	out, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, lastLines(string(out), 12))
	}
	return nil
}

// reloadEdgeWithCompose puts the new configuration into service, touching only
// what the changes reach.
//
// Caddy is reloaded rather than restarted, so connections are not dropped and
// no certificate is re-fetched. CoreDNS re-reads its zone files on a timer by
// itself, but not the Corefile, so a changed zone set needs the container back.
// Headscale reads its configuration only at start; restarting it pauses the
// control plane for a moment, while tunnels already up keep carrying traffic.
func reloadEdgeWithCompose(changes []edgeconfig.Change) error {
	var caddy, coredns, headscale, headscaleUp bool
	for _, c := range changes {
		switch {
		case c.Path == stunBindSetting:
			headscaleUp = true
		case strings.HasPrefix(c.Path, "caddy/"):
			caddy = true
		case strings.HasPrefix(c.Path, "coredns/"):
			coredns = true
		case c.Path == edgeconfig.HeadscaleConfig:
			headscale = true
		}
	}
	runtime := detectContainerRuntime()
	if coredns {
		if !composeRunning(runtime, "coredns") {
			// Nothing to restart: an edge's first apply, before which it had
			// no configuration to start with.
			if err := composeRun(runtime, "up", "-d", "coredns"); err != nil {
				return fmt.Errorf("start coredns: %w", err)
			}
		} else if err := composeRun(runtime, "restart", "coredns"); err != nil {
			return fmt.Errorf("restart coredns: %w", err)
		}
	}
	if headscaleUp {
		// Its published STUN port changed, which compose reads only when it
		// makes the container, so it is made again, on the new configuration
		// too. Forced, because podman-compose does not remake a container
		// whose definition changed.
		if err := composeRun(runtime, "up", "-d", "--force-recreate", "headscale"); err != nil {
			return fmt.Errorf("start headscale: %w", err)
		}
	} else if headscale {
		if err := composeRun(runtime, "restart", "headscale"); err != nil {
			return fmt.Errorf("restart headscale: %w", err)
		}
	}
	if caddy && !composeRunning(runtime, "caddy") {
		if err := composeRun(runtime, "up", "-d", "caddy"); err != nil {
			return fmt.Errorf("start caddy: %w", err)
		}
	} else if caddy {
		if err := composeRun(runtime, "exec", "-T", "caddy",
			"caddy", "reload", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"); err != nil {
			return fmt.Errorf("reload caddy: %w", err)
		}
	}
	return nil
}

// composeRunning reports whether a compose service has a running container.
func composeRunning(runtime, service string) bool {
	out, err := runtimeOutput(meshployInstDir, runtime, "compose", "ps", "-q", service)
	return err == nil && strings.TrimSpace(string(out)) != ""
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func init() {
	domainApplyCmd.Flags().BoolVar(&domainApplyFromEnv, "from-env", false,
		"Build the snapshot from DOMAIN, DNS_MODE, PUBLIC_IP and MESH_IP in .env and write it before rendering")
	domainApplyCmd.Flags().BoolVar(&domainApplyDryRun, "dry-run", false, "Show what would change and write nothing")
	domainApplyCmd.Flags().BoolVar(&domainApplyForce, "force", false, "Write and reload even when nothing differs")
	domainApplyCmd.Flags().BoolVar(&domainApplyNoReload, "no-reload", false,
		"Write the files but leave the edge alone. For callers that start or restart it themselves, such as the installer")
	domainCmd.AddCommand(domainApplyCmd)
	rootCmd.AddCommand(domainCmd)
}

// stunBindSetting names the .env setting compose publishes Headscale's STUN
// port on. A reload is told about it as a change, so Headscale is made again
// on the new port.
const stunBindSetting = ".env:STUN_BIND"

// stunBindFor is where Headscale's STUN port should be published for a
// snapshot: on every address while the gateway runs its own relay on its
// public address, else on the LAN address a local install's relay answers on,
// else nowhere but the loopback (empty: compose's default).
//
// One setting rather than a default nested in another in the compose file,
// which podman-compose before 1.6 reads wrongly.
func stunBindFor(snap hostagent.EdgeSnapshot, lanIP string) string {
	if snap.OwnRelay() {
		return "0.0.0.0"
	}
	return lanIP
}

// stunBindChange is the reload a changed STUN_BIND asks for: Headscale made
// again, so its published port follows .env.
var stunBindChange = edgeconfig.Change{Path: stunBindSetting, Action: edgeconfig.ActionUpdate}

// putSTUNBack is a failed reload's way back when only the STUN port changed
// with it: STUN_BIND as it was, and Headscale made again on it. Left on the
// new value, the next apply would find nothing to change and never retry.
// Returns failed, or why the way back failed too.
func putSTUNBack(out io.Writer, prev string, failed error) error {
	fmt.Fprintf(out, "!  %v\n", failed)
	if err := restoreEnvVar("STUN_BIND", prev); err != nil {
		return fmt.Errorf("%w, and the previous STUN port could not be put back: %v", failed, err)
	}
	if err := reloadEdge([]edgeconfig.Change{stunBindChange}); err != nil {
		return fmt.Errorf("%w; the previous STUN port is back in .env but headscale did not start on it either: %v", failed, err)
	}
	return fmt.Errorf("%w, so the previous STUN port was put back", failed)
}

// restoreEnvVar puts a setting back as it was, absent when it was empty.
func restoreEnvVar(key, value string) error {
	if value == "" {
		return unsetEnvVar(key)
	}
	return setEnvVar(key, value)
}

func stunBindOrDefault(snap hostagent.EdgeSnapshot) string {
	if b := stunBindFor(snap, strings.TrimSpace(readEnvVar("LAN_IP"))); b != "" {
		return b
	}
	return "127.0.0.1"
}

// syncSTUNBind writes STUN_BIND to .env when it differs from what the
// snapshot needs, and reports whether it did. Written to .env rather than
// rendered, so it is not one of the changes, which are files Install writes
// and Restore puts back. An edge whose platform runs elsewhere runs no
// Headscale, and is left alone; so is a host with no .env, which has no
// compose stack to publish anything.
func syncSTUNBind(out io.Writer, snap hostagent.EdgeSnapshot) (bool, error) {
	if snap.PlatformElsewhere {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(meshployInstDir, ".env")); err != nil {
		return false, nil
	}
	want := stunBindFor(snap, strings.TrimSpace(readEnvVar("LAN_IP")))
	if strings.TrimSpace(readEnvVar("STUN_BIND")) == want {
		return false, nil
	}
	if err := restoreEnvVar("STUN_BIND", want); err != nil {
		return false, fmt.Errorf("publish the relay's STUN port: %w", err)
	}
	fmt.Fprintf(out, "✔  STUN to be published on %s\n", stunBindOrDefault(snap))
	return true, nil
}
