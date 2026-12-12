package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/meshploy/apps/cli/internal/edgeconfig"
	"github.com/meshploy/packages/hostagent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// domainTestServer points the command at temporary directories and stubs the
// two things that need a container runtime.
func domainTestServer(t *testing.T, env string) (inst string, validated *[]string, reloads *int) {
	t.Helper()
	inst, host := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(inst, ".env"), []byte(env), 0o600))

	origInst, origHost := meshployInstDir, hostDir
	origValidate, origReload := validateCaddyfile, reloadEdge
	origFromEnv, origDry, origForce, origNoReload := domainApplyFromEnv, domainApplyDryRun, domainApplyForce, domainApplyNoReload
	meshployInstDir, hostDir = inst, host
	t.Cleanup(func() {
		meshployInstDir, hostDir = origInst, origHost
		validateCaddyfile, reloadEdge = origValidate, origReload
		domainApplyFromEnv, domainApplyDryRun, domainApplyForce, domainApplyNoReload = origFromEnv, origDry, origForce, origNoReload
	})

	seen := []string{}
	count := 0
	validateCaddyfile = func(rendered string) error { seen = append(seen, rendered); return nil }
	reloadEdge = func([]edgeconfig.Change) error { count++; return nil }
	domainApplyFromEnv, domainApplyDryRun, domainApplyForce, domainApplyNoReload = false, false, false, false
	return inst, &seen, &count
}

const gatewayEnv = "DOMAIN=example.com\nDNS_MODE=delegation\nPUBLIC_IP=203.0.113.10\nMESH_IP=100.64.0.1\n"

func TestDomainApplyFromEnvWritesTheSnapshotAndTheConfig(t *testing.T) {
	inst, validated, reloads := domainTestServer(t, gatewayEnv)
	domainApplyFromEnv = true

	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))

	snap, err := hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	require.NoError(t, err, "--from-env must leave a snapshot for later runs to read")
	require.Len(t, snap.Domains, 1)
	assert.Equal(t, "example.com", snap.Domains[0].BaseDomain)
	assert.True(t, snap.Domains[0].Primary, "the domain in .env is the one the platform is served on")
	assert.Equal(t, "delegation", snap.Domains[0].DNSMode)

	assert.FileExists(t, filepath.Join(inst, "caddy/Caddyfile"))
	assert.FileExists(t, filepath.Join(inst, "coredns/Corefile"))
	assert.FileExists(t, filepath.Join(inst, "coredns/zones/example.com"))
	assert.Len(t, *validated, 1, "Caddy must be asked before anything is written")
	assert.Equal(t, 1, *reloads)
}

// Safe to run on every start and after every upgrade: an apply that finds
// nothing to do must not reload the edge.
func TestDomainApplyDoesNothingWhenNothingChanged(t *testing.T) {
	_, _, reloads := domainTestServer(t, gatewayEnv)
	domainApplyFromEnv = true
	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))
	require.Equal(t, 1, *reloads)

	out.Reset()
	require.NoError(t, runDomainApply(&out))
	assert.Equal(t, 1, *reloads, "a second apply must not touch the edge")
	assert.Contains(t, out.String(), "Nothing to do")
}

func TestDomainApplyForceReloadsCaddyWhenNothingChanged(t *testing.T) {
	_, _, _ = domainTestServer(t, gatewayEnv)
	domainApplyFromEnv = true
	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))

	// What an edit under caddy/conf.d needs: the generated files are the same,
	// and Caddy must still re-read them.
	var reloaded []string
	reloadEdge = func(changes []edgeconfig.Change) error {
		for _, c := range changes {
			reloaded = append(reloaded, c.Path)
		}
		return nil
	}
	domainApplyForce = true
	out.Reset()
	require.NoError(t, runDomainApply(&out))
	assert.Equal(t, []string{"caddy/Caddyfile"}, reloaded, "a forced apply reloads Caddy alone")
	assert.Contains(t, out.String(), "Caddy reloaded")
}

func TestDomainApplyDryRunWritesNothing(t *testing.T) {
	inst, validated, reloads := domainTestServer(t, gatewayEnv)
	domainApplyFromEnv, domainApplyDryRun = true, true

	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))
	assert.Contains(t, out.String(), "--dry-run")
	assert.Contains(t, out.String(), "create caddy/Caddyfile")

	_, err := os.Stat(filepath.Join(inst, "caddy/Caddyfile"))
	assert.True(t, os.IsNotExist(err))
	assert.Empty(t, *validated)
	assert.Zero(t, *reloads)
}

// The person running this is most likely reaching the gateway over the gateway.
// A configuration Caddy will not accept must never be written.
func TestDomainApplyWritesNothingWhenCaddyRejectsTheConfig(t *testing.T) {
	inst, _, reloads := domainTestServer(t, gatewayEnv)
	domainApplyFromEnv = true
	validateCaddyfile = func(string) error { return errors.New("adapting config: unrecognized directive") }

	var out bytes.Buffer
	err := runDomainApply(&out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was changed")
	_, statErr := os.Stat(filepath.Join(inst, "caddy/Caddyfile"))
	assert.True(t, os.IsNotExist(statErr))
	assert.Zero(t, *reloads)
}

// A valid configuration that nonetheless does not come up has to be undone, or
// the gateway is unreachable by the one person who could fix it.
func TestDomainApplyPutsThePreviousConfigBackWhenTheEdgeDoesNotComeUp(t *testing.T) {
	inst, _, _ := domainTestServer(t, gatewayEnv)
	domainApplyFromEnv = true
	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))
	good, err := os.ReadFile(filepath.Join(inst, "caddy/Caddyfile"))
	require.NoError(t, err)

	// A mode switch, which rewrites the Caddyfile and drops three zones.
	require.NoError(t, os.WriteFile(filepath.Join(inst, ".env"),
		[]byte("DOMAIN=example.com\nDNS_MODE=ondemand\nPUBLIC_IP=203.0.113.10\nMESH_IP=100.64.0.1\n"), 0o600))
	failures := 0
	reloadEdge = func([]edgeconfig.Change) error {
		failures++
		if failures == 1 {
			return errors.New("caddy exited during reload")
		}
		return nil
	}

	out.Reset()
	err = runDomainApply(&out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "previous configuration was put back")

	back, err := os.ReadFile(filepath.Join(inst, "caddy/Caddyfile"))
	require.NoError(t, err)
	assert.Equal(t, string(good), string(back), "the Caddyfile that was serving must be exactly back")
	assert.FileExists(t, filepath.Join(inst, "coredns/zones/_acme-challenge.example.com"),
		"the zones the apply removed must be back too")
	assert.Equal(t, 2, failures, "the restored configuration must be reloaded, not left on disk")
}

func TestDomainApplyNeedsASnapshotOrFromEnv(t *testing.T) {
	domainTestServer(t, gatewayEnv)
	var out bytes.Buffer
	err := runDomainApply(&out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--from-env")
}

func TestSnapshotFromEnvRefusesAnIncompleteInstall(t *testing.T) {
	cases := map[string]string{
		"no domain":    "DNS_MODE=delegation\nPUBLIC_IP=203.0.113.10\n",
		"no public IP": "DOMAIN=example.com\nDNS_MODE=delegation\n",
		"bogus mode":   "DOMAIN=example.com\nDNS_MODE=cloudflare\nPUBLIC_IP=203.0.113.10\n",
		"bogus domain": "DOMAIN=not a domain\nPUBLIC_IP=203.0.113.10\n",
		"a bare label": "DOMAIN=localhost\nPUBLIC_IP=203.0.113.10\n",
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			domainTestServer(t, env)
			_, err := mergeEnvIntoSnapshot(nil)
			require.Error(t, err)
		})
	}
}

// An install that recorded no DNS mode predates the choice, and delegation is
// what those servers are running.
func TestSnapshotFromEnvDefaultsTheModeAndTheMeshAddress(t *testing.T) {
	domainTestServer(t, "DOMAIN=example.com\nPUBLIC_IP=203.0.113.10\n")
	snap, err := mergeEnvIntoSnapshot(nil)
	require.NoError(t, err)
	assert.Equal(t, hostagent.EdgeDNSDelegation, snap.Domains[0].DNSMode)
	assert.Equal(t, "100.64.0.1", snap.MeshIP)
}

// An install with no domain: its local domain is served on the LAN entry .env
// records, and a snapshot that later loses its local domain loses the entry.
func TestSnapshotFromEnvServesALocalInstallOnItsLAN(t *testing.T) {
	domainTestServer(t, "DOMAIN=meshbox.internal\nDNS_MODE=local\nMESH_IP=100.64.0.1\nLAN_IP=192.168.1.20\nLAN_NAME=meshbox.local\n")
	snap, err := mergeEnvIntoSnapshot(nil)
	require.NoError(t, err)
	require.NotNil(t, snap.LAN)
	assert.Equal(t, "192.168.1.20", snap.LAN.IP)
	assert.Equal(t, 8443, snap.LAN.HeadscalePortOrDefault())
	assert.True(t, snap.LocalOnly())

	domainTestServer(t, "DOMAIN=meshbox.internal\nDNS_MODE=local\nMESH_IP=100.64.0.1\n")
	_, err = mergeEnvIntoSnapshot(nil)
	require.Error(t, err, "a local install with no LAN address cannot be served")
}

// The staged file has to sit beside the real one, or `import conf.d/*.caddy`
// resolves against a directory with none of the operator's configuration in it
// and validation passes something that then fails on reload.
func TestStagedCaddyfileSitsBesideTheRealOne(t *testing.T) {
	assert.Equal(t, "caddy", filepath.Dir(edgeconfig.StagedCaddyfile))
}

// An installer re-run on a gateway that has since added base domains must not
// silently stop serving them. .env is authoritative only for which domain is
// primary; it says nothing about the others.
func TestApplyFromEnvKeepsTheOtherBaseDomains(t *testing.T) {
	inst, _, _ := domainTestServer(t, gatewayEnv)
	require.NoError(t, hostagent.WriteEdgeSnapshot(hostDir, hostagent.EdgeSnapshot{
		PublicIP: "203.0.113.10", MeshIP: "100.64.0.1",
		Domains: []hostagent.EdgeDomain{
			{BaseDomain: "example.com", InternalSubdomain: "internal", DNSMode: "delegation", Primary: true},
			{BaseDomain: "second.test", InternalSubdomain: "internal", DNSMode: "ondemand"},
		},
	}))

	domainApplyFromEnv = true
	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))

	snap, err := hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	require.NoError(t, err)
	require.Len(t, snap.Domains, 2, "the second base domain must survive an installer re-run")
	assert.FileExists(t, filepath.Join(inst, "coredns/zones/internal.second.test"))
}

// Changing DOMAIN in .env moves the primary. The domain that was primary stays
// a base domain and keeps serving - it is not removed, because routes on it are
// still answering and nothing has said to retire it.
func TestApplyFromEnvMovesThePrimaryWithoutDroppingTheOldOne(t *testing.T) {
	_, _, _ = domainTestServer(t, "DOMAIN=new.test\nDNS_MODE=delegation\nPUBLIC_IP=203.0.113.10\nMESH_IP=100.64.0.1\n")
	require.NoError(t, hostagent.WriteEdgeSnapshot(hostDir, hostagent.EdgeSnapshot{
		PublicIP: "203.0.113.10", MeshIP: "100.64.0.1",
		Domains: []hostagent.EdgeDomain{
			{BaseDomain: "old.test", InternalSubdomain: "internal", DNSMode: "delegation", Primary: true},
		},
	}))

	domainApplyFromEnv = true
	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))

	snap, err := hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	require.NoError(t, err)
	require.Len(t, snap.Domains, 2)
	assert.Equal(t, "new.test", snap.Primary().BaseDomain)
	var old *hostagent.EdgeDomain
	for i := range snap.Domains {
		if snap.Domains[i].BaseDomain == "old.test" {
			old = &snap.Domains[i]
		}
	}
	require.NotNil(t, old, "the previous primary must remain a base domain")
	assert.False(t, old.Primary)
}

// The installer writes the files and starts the containers itself, so a reload
// at that point would be aimed at containers that do not exist yet.
func TestApplyNoReloadWritesTheFilesAndLeavesTheEdgeAlone(t *testing.T) {
	inst, validated, reloads := domainTestServer(t, gatewayEnv)
	domainApplyFromEnv, domainApplyNoReload = true, true

	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))
	assert.FileExists(t, filepath.Join(inst, "caddy/Caddyfile"))
	assert.Len(t, *validated, 1, "the config is still checked before it is written")
	assert.Zero(t, *reloads)
	assert.Contains(t, out.String(), "Not reloading")
}

// The host agent's path. The API can leave a domain set in the inbox and
// nothing else: it has no root on the host and no Docker socket, so the edge
// changes only when this request asks for it.
func TestDomainApplyRequestServesWhatTheAPILeftInTheInbox(t *testing.T) {
	inst, validated, reloads := domainTestServer(t, gatewayEnv)

	desired := hostagent.EdgeSnapshot{
		PublicIP: "203.0.113.10", MeshIP: "100.64.0.1",
		Domains: []hostagent.EdgeDomain{
			{BaseDomain: "example.com", InternalSubdomain: "internal", DNSMode: "delegation", Primary: true},
			{BaseDomain: "second.test", InternalSubdomain: "internal", DNSMode: "ondemand"},
		},
	}
	require.NoError(t, hostagent.WriteDesiredEdgeSnapshot(hostagent.Local(hostDir), desired))

	// Writing it changes nothing on its own.
	_, err := os.Stat(filepath.Join(inst, "caddy/Caddyfile"))
	require.True(t, os.IsNotExist(err))

	body, err := runDomainApplyRequest(false)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(inst, "caddy/Caddyfile"))
	assert.FileExists(t, filepath.Join(inst, "coredns/zones/internal.second.test"))
	assert.Len(t, *validated, 1)
	assert.Equal(t, 1, *reloads)

	// state/ records what is installed, so the console can read back what the
	// gateway is actually serving.
	installed, err := hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	require.NoError(t, err)
	assert.Len(t, installed.Domains, 2)

	var report map[string]any
	require.NoError(t, json.Unmarshal(body, &report))
	assert.Equal(t, false, report["dry_run"])
}

// state/ must never claim the gateway is serving something it is not.
func TestDomainApplyRequestRecordsNothingWhenTheApplyFails(t *testing.T) {
	domainTestServer(t, gatewayEnv)
	require.NoError(t, hostagent.WriteDesiredEdgeSnapshot(hostagent.Local(hostDir), hostagent.EdgeSnapshot{
		PublicIP: "203.0.113.10", MeshIP: "100.64.0.1",
		Domains: []hostagent.EdgeDomain{{BaseDomain: "example.com", InternalSubdomain: "internal", DNSMode: "delegation", Primary: true}},
	}))
	validateCaddyfile = func(string) error { return errors.New("unrecognized directive") }

	_, err := runDomainApplyRequest(false)
	require.Error(t, err)
	_, statErr := hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	assert.True(t, os.IsNotExist(statErr), "nothing must be recorded as installed")
}

func TestDomainApplyRequestDryRunWritesNothing(t *testing.T) {
	inst, _, reloads := domainTestServer(t, gatewayEnv)
	require.NoError(t, hostagent.WriteDesiredEdgeSnapshot(hostagent.Local(hostDir), hostagent.EdgeSnapshot{
		PublicIP: "203.0.113.10", MeshIP: "100.64.0.1",
		Domains: []hostagent.EdgeDomain{{BaseDomain: "example.com", InternalSubdomain: "internal", DNSMode: "delegation", Primary: true}},
	}))

	body, err := runDomainApplyRequest(true)
	require.NoError(t, err)
	_, statErr := os.Stat(filepath.Join(inst, "caddy/Caddyfile"))
	assert.True(t, os.IsNotExist(statErr))
	assert.Zero(t, *reloads)
	_, statErr = hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	assert.True(t, os.IsNotExist(statErr))
	assert.Contains(t, string(body), "\"dry_run\":true")
}

func TestDomainApplyRequestNeedsADomainSet(t *testing.T) {
	domainTestServer(t, gatewayEnv)
	_, err := runDomainApplyRequest(false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), hostagent.EdgeDesiredFile)
}

// The API chooses the contents of that file, so the agent trusts nothing about
// it but its shape. A name carrying Caddy or zone syntax would otherwise be
// written straight into the configuration of what serves this machine.
func TestDomainApplyRequestRefusesADomainSetItCannotTrust(t *testing.T) {
	domainTestServer(t, gatewayEnv)
	// Past WriteDesiredEdgeSnapshot's own validation, by writing the file raw.
	raw := `{"public_ip":"203.0.113.10","mesh_ip":"100.64.0.1","domains":[` +
		`{"base_domain":"evil.test {\n}\n:80 {\nreverse_proxy attacker","internal_subdomain":"internal","dns_mode":"delegation","primary":true}]}`
	path := filepath.Join(hostDir, hostagent.EdgeDesiredFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(raw), 0o644))

	_, err := runDomainApplyRequest(false)
	require.Error(t, err)
}

const providerID = "0b6f3c2e-6a1d-4f7e-9a51-2c8d4e7f1a90"

func providerEdge() hostagent.EdgeSnapshot {
	return hostagent.EdgeSnapshot{
		PublicIP: "203.0.113.10", MeshIP: "100.64.0.1",
		Domains: []hostagent.EdgeDomain{{
			BaseDomain: "example.com", InternalSubdomain: "internal", DNSMode: hostagent.EdgeDNSOnDemand, Primary: true,
			DNSProvider: &hostagent.EdgeDNSProvider{ID: providerID, Kind: hostagent.EdgeDNSCloudflare},
		}},
	}
}

// The API leaves the token beside the snapshot; the apply puts it where Caddy
// reads it, takes it out of the inbox, and keeps it out of everything the API
// reads back. A new token alone reloads Caddy; a provider no longer named
// loses its token.
func TestDomainApplyRequestInstallsTheDNSProviderToken(t *testing.T) {
	inst, validated, reloads := domainTestServer(t, gatewayEnv)
	require.NoError(t, hostagent.WriteDesiredEdgeSnapshot(hostagent.Local(hostDir), providerEdge()))
	require.NoError(t, hostagent.WriteDNSCredentials(hostagent.Local(hostDir), hostagent.DNSCredentials{providerID: "secret-token-1"}))

	body, err := runDomainApplyRequest(false)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "secret-token-1")
	secret := filepath.Join(inst, edgeconfig.SecretsDir, providerID)
	got, err := os.ReadFile(secret)
	require.NoError(t, err)
	assert.Equal(t, "secret-token-1", string(got))
	assert.NoFileExists(t, filepath.Join(hostDir, hostagent.DNSCredentialsFile), "the token must not wait in the inbox")
	installed, err := os.ReadFile(filepath.Join(hostDir, hostagent.EdgeSnapshotFile))
	require.NoError(t, err)
	assert.NotContains(t, string(installed), "secret-token-1")
	require.Len(t, *validated, 1)
	assert.Contains(t, (*validated)[0], "dns cloudflare {file./etc/caddy/secrets/"+providerID+"}")
	assert.NotContains(t, (*validated)[0], "secret-token-1")
	assert.Equal(t, 1, *reloads)

	// The same snapshot, a new token: nothing rendered differs, and Caddy must
	// still load the token.
	require.NoError(t, hostagent.WriteDNSCredentials(hostagent.Local(hostDir), hostagent.DNSCredentials{providerID: "secret-token-2"}))
	_, err = runDomainApplyRequest(false)
	require.NoError(t, err)
	assert.Equal(t, 2, *reloads)

	// The provider dropped: its token goes once the new edge is serving.
	plain := providerEdge()
	plain.Domains[0].DNSProvider = nil
	require.NoError(t, hostagent.WriteDesiredEdgeSnapshot(hostagent.Local(hostDir), plain))
	_, err = runDomainApplyRequest(false)
	require.NoError(t, err)
	assert.NoFileExists(t, secret)
}

// A provider with no token on the host and none handed over stops the apply
// before Caddy is asked: it would read an empty token and fail every
// certificate. And a token Caddy quotes back is not passed on.
func TestDomainApplyRequestWithoutAToken(t *testing.T) {
	_, validated, reloads := domainTestServer(t, gatewayEnv)
	require.NoError(t, hostagent.WriteDesiredEdgeSnapshot(hostagent.Local(hostDir), providerEdge()))
	_, err := runDomainApplyRequest(false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no token for DNS provider")
	assert.Empty(t, *validated)
	assert.Zero(t, *reloads)

	require.NoError(t, hostagent.WriteDNSCredentials(hostagent.Local(hostDir), hostagent.DNSCredentials{providerID: "bad-token"}))
	validateCaddyfile = func(string) error { return errors.New("API token 'bad-token' appears invalid") }
	_, err = runDomainApplyRequest(false)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "bad-token")
	assert.Contains(t, err.Error(), "[token]")
}

// An edge's first apply finds no Caddy or CoreDNS to reload, because they had
// no configuration to start with: it starts them. A running edge is reloaded
// as before.
func TestAnApplyStartsAnEdgeThatIsNotRunning(t *testing.T) {
	origCompose, origOut := composeExec, runtimeOutput
	t.Cleanup(func() { composeExec, runtimeOutput = origCompose, origOut })
	running := false
	var calls []string
	composeExec = func(_, _ string, args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	runtimeOutput = func(_, _ string, args ...string) ([]byte, error) {
		if running {
			return []byte("abc123\n"), nil
		}
		return nil, nil
	}
	changes := []edgeconfig.Change{{Path: "caddy/Caddyfile"}, {Path: "coredns/Corefile"}}
	if err := reloadEdgeWithCompose(changes); err != nil {
		t.Fatal(err)
	}
	if want := []string{"up -d coredns", "up -d caddy"}; !slices.Equal(calls, want) {
		t.Fatalf("not running: %v, want %v", calls, want)
	}
	calls, running = nil, true
	if err := reloadEdgeWithCompose(changes); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != "restart coredns" || !strings.HasPrefix(calls[1], "exec -T caddy caddy reload") {
		t.Fatalf("running: %v", calls)
	}
}

// MESH_RELAY in .env runs the gateway's own relay and publishes its STUN
// port on every address; cleared, Headscale goes back to Tailscale's relays
// and the port back to the loopback.
func TestDomainApplyRunsTheGatewaysRelayFromEnv(t *testing.T) {
	inst, _, _ := domainTestServer(t, gatewayEnv+"MESH_RELAY=own\n")
	var reloaded [][]edgeconfig.Change
	reloadEdge = func(c []edgeconfig.Change) error { reloaded = append(reloaded, c); return nil }
	domainApplyFromEnv = true

	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))
	hs, err := os.ReadFile(filepath.Join(inst, edgeconfig.HeadscaleConfig))
	require.NoError(t, err)
	assert.Contains(t, string(hs), "verify_clients: true")
	assert.Contains(t, string(hs), "ipv4: 203.0.113.10")
	assert.Contains(t, string(hs), "controlplane.tailscale.com", "own keeps Tailscale's relays as a fallback")
	assert.Equal(t, "0.0.0.0", readEnvVar("STUN_BIND"))
	require.Len(t, reloaded, 1)
	assert.True(t, slices.ContainsFunc(reloaded[0], func(c edgeconfig.Change) bool { return c.Path == stunBindSetting }),
		"Headscale is made again on its new STUN port")

	// Nothing differs the second time, so nothing is touched.
	require.NoError(t, runDomainApply(&out))
	assert.Len(t, reloaded, 1)

	env, err := os.ReadFile(filepath.Join(inst, ".env"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(inst, ".env"),
		[]byte(strings.Replace(string(env), "MESH_RELAY=own\n", "", 1)), 0o600))
	require.NoError(t, runDomainApply(&out))
	hs, err = os.ReadFile(filepath.Join(inst, edgeconfig.HeadscaleConfig))
	require.NoError(t, err)
	assert.NotContains(t, string(hs), "verify_clients")
	assert.Empty(t, readEnvVar("STUN_BIND"))
	env, err = os.ReadFile(filepath.Join(inst, ".env"))
	require.NoError(t, err)
	assert.NotContains(t, string(env), "STUN_BIND=", "the compose default is the loopback")
	assert.Len(t, reloaded, 2)
}

// A local install's STUN port stays on its LAN address, whatever MESH_RELAY
// says, as its relay does.
func TestALocalInstallPublishesSTUNOnItsLAN(t *testing.T) {
	_, _, _ = domainTestServer(t, "DOMAIN=meshbox.internal\nDNS_MODE=local\nMESH_IP=100.64.0.1\nLAN_IP=192.168.1.20\nMESH_RELAY=own-only\n")
	domainApplyFromEnv = true
	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))
	assert.Equal(t, "192.168.1.20", readEnvVar("STUN_BIND"))
}

func TestDomainApplyRefusesAnUnknownRelayMode(t *testing.T) {
	inst, validated, reloads := domainTestServer(t, gatewayEnv+"MESH_RELAY=tailscale\n")
	domainApplyFromEnv = true
	var out bytes.Buffer
	err := runDomainApply(&out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MESH_RELAY")
	assert.NoFileExists(t, filepath.Join(inst, "caddy/Caddyfile"))
	assert.Empty(t, *validated)
	assert.Zero(t, *reloads)
}

// An edge that does not come up is put back whole: the STUN port with the
// files.
func TestAFailedApplyPutsTheSTUNPortBack(t *testing.T) {
	_, _, _ = domainTestServer(t, gatewayEnv+"MESH_RELAY=own-only\n")
	reloadEdge = func([]edgeconfig.Change) error { return errors.New("headscale exited") }
	domainApplyFromEnv = true
	var out bytes.Buffer
	require.Error(t, runDomainApply(&out))
	assert.Empty(t, readEnvVar("STUN_BIND"))
}

// Only the STUN port differs (an older install getting STUN_BIND, or a new
// LAN address): a Headscale that does not come up on it gets the old port
// back, so the next apply still sees the change and tries again.
func TestAFailedSTUNOnlyReloadPutsThePortBack(t *testing.T) {
	_, _, _ = domainTestServer(t, gatewayEnv+"MESH_RELAY=own\n")
	domainApplyFromEnv = true
	var out bytes.Buffer
	require.NoError(t, runDomainApply(&out))
	require.NoError(t, unsetEnvVar("STUN_BIND"))

	for _, force := range []bool{false, true} {
		domainApplyForce = force
		var reloaded [][]edgeconfig.Change
		reloadEdge = func(c []edgeconfig.Change) error {
			reloaded = append(reloaded, c)
			if len(reloaded) == 1 {
				return errors.New("headscale exited")
			}
			return nil
		}
		err := runDomainApply(&out)
		require.Error(t, err, "force=%v", force)
		assert.Contains(t, err.Error(), "previous STUN port was put back")
		assert.Empty(t, readEnvVar("STUN_BIND"), "force=%v", force)
		require.Len(t, reloaded, 2, "force=%v", force)
		assert.Equal(t, []edgeconfig.Change{stunBindChange}, reloaded[1], "Headscale made again on the old port")
	}

	// The next apply still sees the port to change, and makes it.
	domainApplyForce = false
	reloads := 0
	reloadEdge = func([]edgeconfig.Change) error { reloads++; return nil }
	require.NoError(t, runDomainApply(&out))
	assert.Equal(t, "0.0.0.0", readEnvVar("STUN_BIND"))
	assert.Equal(t, 1, reloads)
}
