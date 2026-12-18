package edgeconfig

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/meshploy/packages/hostagent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func snapshot(domains ...hostagent.EdgeDomain) hostagent.EdgeSnapshot {
	return hostagent.EdgeSnapshot{
		PublicIP: "203.0.113.10",
		MeshIP:   "100.64.0.1",
		Domains:  domains,
	}
}

func domain(name, mode string, primary bool) hostagent.EdgeDomain {
	return hostagent.EdgeDomain{
		BaseDomain: name, InternalSubdomain: "internal", DNSMode: mode, Primary: primary,
	}
}

const testProviderID = "0b6f3c2e-6a1d-4f7e-9a51-2c8d4e7f1a90"

func withProvider(d hostagent.EdgeDomain) hostagent.EdgeDomain {
	d.DNSProvider = &hostagent.EdgeDNSProvider{ID: testProviderID, Kind: hostagent.EdgeDNSCloudflare}
	return d
}

// withConsoleNames serves an edition's doors as the console is.
func withConsoleNames(s hostagent.EdgeSnapshot, names ...string) hostagent.EdgeSnapshot {
	s.ConsoleNames = names
	return s
}

// reserved makes d one project's.
func reserved(d hostagent.EdgeDomain) hostagent.EdgeDomain {
	d.Project = true
	return d
}

// elsewhere is an edge whose platform runs on another machine.
func elsewhere(s hostagent.EdgeSnapshot) hostagent.EdgeSnapshot {
	s.MeshIP = "100.64.0.2"
	s.PlatformElsewhere = true
	s.PlatformAPI = "http://100.64.0.1:4000"
	return s
}

// local is an install with no domain: one local base domain, reached on the
// local network, no public address.
func local() hostagent.EdgeSnapshot {
	return hostagent.EdgeSnapshot{
		MeshIP:  "100.64.0.1",
		Domains: []hostagent.EdgeDomain{domain("meshbox.internal", hostagent.EdgeDNSLocal, true)},
		LAN:     &hostagent.EdgeLAN{IP: "192.168.1.20", Name: "meshbox.local"},
	}
}

// withRelay sets the mesh's relay mode.
func withRelay(s hostagent.EdgeSnapshot, mode string) hostagent.EdgeSnapshot {
	s.Relay = mode
	return s
}

// withACMEEmail adds ZeroSSL as the second issuer.
func withACMEEmail(s hostagent.EdgeSnapshot) hostagent.EdgeSnapshot {
	s.ACMEEmail = "ops@example.com"
	return s
}

// The golden files are the review surface for this package. A change to a
// template shows up as a diff in what a real gateway would be served, which is
// the only way to read a change to an edge configuration and know what it does.
func TestRenderMatchesGolden(t *testing.T) {
	cases := []struct {
		name string
		snap hostagent.EdgeSnapshot
	}{
		{"delegation", snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true))},
		{"ondemand", snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true))},
		// The case the file-swapping scheme could not express at all.
		{"mixed", snapshot(
			domain("example.com", hostagent.EdgeDNSDelegation, true),
			domain("second.test", hostagent.EdgeDNSOnDemand, false),
		)},
		// An on-demand primary whose records Cloudflare writes, beside one
		// whose records are kept by hand.
		// A pool: an edition's door on the primary, and a space's domain
		// reserved for its project, where that door opens too.
		{"project", withConsoleNames(snapshot(
			domain("pool.example.com", hostagent.EdgeDNSOnDemand, true),
			reserved(withProvider(domain("acme.eu.example.com", hostagent.EdgeDNSOnDemand, false))),
		), "apps")},
		// An edge whose platform runs on another machine: the apps alone.
		{"elsewhere", elsewhere(snapshot(
			domain("example.com", hostagent.EdgeDNSDelegation, true),
			withProvider(domain("second.test", hostagent.EdgeDNSOnDemand, false)),
		))},
		// An install with no domain.
		{"local", local()},
		// The same install once it has a domain of its own, still primary on
		// its local one: the local network keeps serving.
		{"local-plus", func() hostagent.EdgeSnapshot {
			s := local()
			s.PublicIP = "203.0.113.10"
			s.Domains = append(s.Domains, domain("example.com", hostagent.EdgeDNSOnDemand, false))
			return s
		}()},
		// The gateway's own relay, Tailscale's kept as a fallback, and alone.
		{"relay-own", withRelay(snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true)), hostagent.EdgeRelayOwn)},
		{"relay-own-only", withRelay(snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true)), hostagent.EdgeRelayOwnOnly)},
		{"provider", withACMEEmail(snapshot(
			withProvider(domain("example.com", hostagent.EdgeDNSOnDemand, true)),
			domain("second.test", hostagent.EdgeDNSOnDemand, false),
		))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files, err := Render(c.snap)
			require.NoError(t, err)

			dir := filepath.Join("testdata", c.name)
			if *update {
				require.NoError(t, os.RemoveAll(dir))
				for _, p := range files.Paths() {
					out := filepath.Join(dir, p)
					require.NoError(t, os.MkdirAll(filepath.Dir(out), 0o755))
					require.NoError(t, os.WriteFile(out, []byte(files[p]), 0o644))
				}
				return
			}
			for _, p := range files.Paths() {
				want, err := os.ReadFile(filepath.Join(dir, p))
				require.NoError(t, err, "no golden file for %s - run: go test ./internal/edgeconfig -update", p)
				assert.Equal(t, string(want), files[p], "%s differs from its golden file", p)
			}
			assert.Equal(t, goldenPaths(t, dir), files.Paths(), "the set of generated files changed")
		})
	}
}

func goldenPaths(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	}))
	sort.Strings(out)
	return out
}

// Ties the generator to the files it replaced.
//
// testdata/retired holds the two Caddyfiles the deploy tarball used to ship,
// frozen at the commit that stopped shipping them. They are what every existing
// gateway is serving, so the first thing a generator has to do is not lose any
// of it: a dropped site block or a changed upstream is a gateway that stops
// answering on a name it used to. Compared by what the file does - which
// addresses it serves, where each one proxies, which TLS stanzas it carries -
// rather than byte for byte, because generation necessarily rewrites the
// comments and writes real domains where the old file left {$DOMAIN} for Caddy
// to expand.
func TestRenderCoversTheShippedCaddyfiles(t *testing.T) {
	cases := []struct {
		file string
		mode string
	}{
		{"Caddyfile", hostagent.EdgeDNSDelegation},
		{"Caddyfile.ondemand", hostagent.EdgeDNSOnDemand},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			shipped, err := os.ReadFile(filepath.Join("testdata", "retired", c.file))
			require.NoError(t, err)
			// The shipped files named the loopback "localhost"; the template
			// writes 127.0.0.1, the same upstream on every image.
			expanded := strings.NewReplacer(
				"{$DOMAIN}", "example.com",
				"{$MESH_IP}", "100.64.0.1",
				"{$PUBLIC_IP}", "203.0.113.10",
				"localhost:", "127.0.0.1:",
			).Replace(string(shipped))

			files, err := Render(snapshot(domain("example.com", c.mode, true)))
			require.NoError(t, err)
			got := files["caddy/Caddyfile"]

			// Both files explain themselves at length, and the prose names
			// directives. Only what Caddy reads is compared.
			expanded, got = withoutComments(expanded), withoutComments(got)

			assert.Equal(t, siteAddresses(expanded), siteAddresses(got),
				"the generated Caddyfile must serve exactly the addresses the shipped one does")
			assert.Equal(t, upstreams(expanded), upstreams(got),
				"every upstream in the shipped Caddyfile must still be proxied to")

			// The two stanzas that decide whether a certificate can be obtained
			// at all, and the one that stops a workload route being reachable
			// over the mesh.
			for _, directive := range tlsDirectives(expanded) {
				assert.Contains(t, got, directive,
					"the shipped %s uses %q and the generated one does not", c.file, directive)
			}
			assert.Contains(t, got, "bind 100.64.0.1", "the internal zone must stay bound to the mesh address")
		})
	}
}

// withoutComments drops comment lines, so prose that happens to name a
// directive is not read as one.
func withoutComments(caddyfile string) string {
	out := []string{}
	for _, line := range strings.Split(caddyfile, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// siteAddresses returns the address of every site block, in order. A site block
// opens at column 0 with the address and a brace.
var siteRe = regexp.MustCompile(`(?m)^([^\s#{][^{\n]*)\{\s*$`)

func siteAddresses(caddyfile string) []string {
	out := []string{}
	for _, m := range siteRe.FindAllStringSubmatch(caddyfile, -1) {
		addr := strings.TrimSpace(m[1])
		// Skip the ones that are not site addresses: `import` has no brace, a
		// snippet's name is in parentheses, and a nested directive at column 0
		// would be a syntax error anyway.
		if addr == "" || strings.HasPrefix(addr, "(") {
			continue
		}
		out = append(out, addr)
	}
	sort.Strings(out)
	return out
}

var upstreamRe = regexp.MustCompile(`reverse_proxy\s+(\S+)`)

func upstreams(caddyfile string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range upstreamRe.FindAllStringSubmatch(caddyfile, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	sort.Strings(out)
	return out
}

// tlsDirectives picks the TLS lines whose absence would silently stop a
// certificate being issued.
func tlsDirectives(caddyfile string) []string {
	out := []string{}
	for _, line := range strings.Split(caddyfile, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "zone_file_path "),
			strings.HasPrefix(line, "resolvers "),
			line == "tls internal",
			line == "tls force_automate",
			line == "on_demand":
			out = append(out, line)
		}
	}
	return out
}

func TestRenderRefusesAnUnusableSnapshot(t *testing.T) {
	cases := map[string]hostagent.EdgeSnapshot{
		"no domains":  snapshot(),
		"no primary":  snapshot(domain("example.com", hostagent.EdgeDNSDelegation, false)),
		"two primary": snapshot(domain("a.test", hostagent.EdgeDNSDelegation, true), domain("b.test", hostagent.EdgeDNSDelegation, true)),
		"unknown mode": snapshot(hostagent.EdgeDomain{
			BaseDomain: "example.com", InternalSubdomain: "internal", DNSMode: "cloudflare", Primary: true,
		}),
		// A name carrying Caddy or zone-file syntax would be rendered straight
		// into the configuration of the thing that serves this machine.
		"a domain that is really a directive": snapshot(hostagent.EdgeDomain{
			BaseDomain:        "evil.test {\n}\n:80 {\n reverse_proxy attacker",
			InternalSubdomain: "internal", DNSMode: hostagent.EdgeDNSDelegation, Primary: true,
		}),
		"an internal subdomain with a dot": snapshot(hostagent.EdgeDomain{
			BaseDomain: "example.com", InternalSubdomain: "a.b", DNSMode: hostagent.EdgeDNSDelegation, Primary: true,
		}),
	}
	for name, snap := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Render(snap)
			require.Error(t, err)
		})
	}

	missingAddr := snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true))
	missingAddr.MeshIP = ""
	_, err := Render(missingAddr)
	require.Error(t, err)
}

// Rendering is compared with what is on disk and skipped when they match, so an
// unchanged snapshot must produce identical bytes. Ordering that followed the
// database's row order would rewrite the files, and reload the edge, for no
// change at all.
func TestRenderIsStableAndOrderIndependent(t *testing.T) {
	a := snapshot(
		domain("zebra.test", hostagent.EdgeDNSOnDemand, false),
		domain("example.com", hostagent.EdgeDNSDelegation, true),
		domain("alpha.test", hostagent.EdgeDNSDelegation, false),
	)
	b := snapshot(
		domain("alpha.test", hostagent.EdgeDNSDelegation, false),
		domain("zebra.test", hostagent.EdgeDNSOnDemand, false),
		domain("example.com", hostagent.EdgeDNSDelegation, true),
	)
	first, err := Render(a)
	require.NoError(t, err)
	second, err := Render(b)
	require.NoError(t, err)
	assert.Equal(t, first, second, "the same domains in a different order must render identically")

	again, err := Render(a)
	require.NoError(t, err)
	assert.Equal(t, first, again)

	// The primary leads, whatever it sorts as alphabetically.
	caddyfile := first["caddy/Caddyfile"]
	assert.Less(t, strings.Index(caddyfile, "example.com"), strings.Index(caddyfile, "alpha.test"))
}

// Every zone the Corefile serves must be a file the render produced, or CoreDNS
// starts with a block pointing at nothing.
func TestEveryZoneTheCorefileNamesIsGenerated(t *testing.T) {
	files, err := Render(snapshot(
		domain("example.com", hostagent.EdgeDNSDelegation, true),
		domain("second.test", hostagent.EdgeDNSOnDemand, false),
	))
	require.NoError(t, err)

	re := regexp.MustCompile(`(?m)^\s*file /etc/coredns/zones/(\S+)`)
	matches := re.FindAllStringSubmatch(files["coredns/Corefile"], -1)
	require.NotEmpty(t, matches)
	for _, m := range matches {
		_, ok := files["coredns/zones/"+m[1]]
		assert.True(t, ok, "the Corefile serves zone %q but no file was generated for it", m[1])
	}
	// Four zones for the delegated domain, one for the on-demand one.
	assert.Len(t, matches, 5)
}

// A domain whose DNS stays with the operator's provider gets its mesh zone and
// nothing else. Serving the public zone would make this gateway authoritative
// for a name it does not hold, so a resolver pointed at it directly would
// disagree with the operator's own provider.
func TestAnOnDemandDomainServesOnlyItsMeshZone(t *testing.T) {
	files, err := Render(snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true)))
	require.NoError(t, err)

	assert.Equal(t, []string{
		"caddy/Caddyfile",
		"coredns/Corefile",
		"coredns/zones/internal.example.com",
		HeadscaleConfig,
	}, files.Paths())

	corefile := files["coredns/Corefile"]
	assert.NotContains(t, corefile, "\nexample.com:53", "no public zone for a domain nobody delegates here")
	assert.NotContains(t, corefile, "_acme-challenge", "no challenge zone without DNS-01")
	assert.Contains(t, corefile, "internal.example.com:53")

	// Nothing may reference a file that is no longer rendered, or CoreDNS and
	// Caddy start pointing at zones that do not exist.
	assert.NotContains(t, files["caddy/Caddyfile"], "zone_file_path")

	// Flipping the mode back brings them straight back: they are not kept
	// against a later switch, because the switch re-renders.
	back, err := Render(snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true)))
	require.NoError(t, err)
	assert.Len(t, back.Paths(), 7)
}

// An operator's own configuration has to survive a regeneration, because the
// file it would otherwise live in is rewritten without warning.
func TestGeneratedFilesSayTheyAreGeneratedAndLeaveAWayIn(t *testing.T) {
	files, err := Render(snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true)))
	require.NoError(t, err)
	for _, p := range files.Paths() {
		assert.Contains(t, files[p], "generated", "%s must say it is generated", p)
	}
	assert.Contains(t, files["caddy/Caddyfile"], "import conf.d/*.caddy")
	for _, p := range files.Paths() {
		assert.True(t, strings.HasSuffix(files[p], "\n"), "%s must end with a newline", p)
		assert.NotContains(t, files[p], "\n\n\n", "%s has a run of blank lines", p)
	}
}

// Runs the real Caddy over every golden Caddyfile.
//
// The generator's output is only as good as Caddy's opinion of it, and a
// Caddyfile that does not parse takes the gateway off the internet. Skipped
// when no Caddy is on PATH; the module Meshploy's delegation config needs
// (`dns meshploy`) is not in the stock binary, so the image this repo builds is
// what to reach for:
//
//	podman run --rm -v "$PWD/testdata/mixed/caddy:/w:z" ghcr.io/meshploy/caddy \
//	  caddy validate --config /w/Caddyfile --adapter caddyfile
//
// All three golden configurations were validated that way on 2026-09-23,
// including the mixed one - which also confirmed that `import conf.d/*.caddy`
// matching no files is not an error, so a fresh install needs no placeholder.
func TestGoldenCaddyfilesAreValid(t *testing.T) {
	caddy, err := exec.LookPath("caddy")
	if err != nil {
		t.Skip("no caddy on PATH; see the comment above for the container command")
	}
	for _, c := range []string{"delegation", "ondemand", "mixed", "elsewhere"} {
		t.Run(c, func(t *testing.T) {
			cmd := exec.Command(caddy, "validate",
				"--config", filepath.Join("testdata", c, "caddy", "Caddyfile"),
				"--adapter", "caddyfile")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "caddy rejected the generated config:\n%s", out)
		})
	}
}

// Headscale tells each node which zones to ask the gateway's DNS for. CoreDNS
// serves every base domain's internal zone on the mesh address, but a node
// only asks for the zones listed here - so with the primary's alone, an
// internal route on any other domain never resolved.
func TestHeadscaleSendsEveryInternalZoneToTheMesh(t *testing.T) {
	files, err := Render(snapshot(
		domain("example.com", hostagent.EdgeDNSDelegation, true),
		domain("second.test", hostagent.EdgeDNSOnDemand, false),
	))
	require.NoError(t, err)
	hs := files[HeadscaleConfig]
	assert.Contains(t, hs, `"internal.example.com":`)
	assert.Contains(t, hs, `"internal.second.test":`)
	assert.Contains(t, hs, "server_url: https://headscale.example.com")
	assert.Contains(t, hs, "base_domain: mesh.example.com")
}

// An edge whose platform runs elsewhere has no Headscale of its own: its
// configuration is not rendered there, so an apply never writes or restarts
// one. Caddy and CoreDNS are rendered as before.
func TestAnEdgeWithThePlatformElsewhereRendersNoHeadscale(t *testing.T) {
	files, err := Render(elsewhere(snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true))))
	require.NoError(t, err)
	assert.NotContains(t, files, HeadscaleConfig)
	assert.Contains(t, files, "caddy/Caddyfile")
	assert.Contains(t, files, "coredns/Corefile")
	assert.Contains(t, files, "coredns/zones/internal.example.com")
}

// The platform's names are the other machine's to serve, and its public zone
// is kept there: the edge serves the apps, asks the API over the mesh before
// issuing a certificate on demand, and answers only the challenge zones.
func TestAnEdgeWithThePlatformElsewhereServesTheAppsAlone(t *testing.T) {
	files, err := Render(withConsoleNames(elsewhere(snapshot(
		domain("example.com", hostagent.EdgeDNSDelegation, true),
		reserved(withProvider(domain("acme.test", hostagent.EdgeDNSOnDemand, false))),
	)), "apps"))
	require.NoError(t, err)
	caddy := files["caddy/Caddyfile"]
	for _, gone := range []string{"127.0.0.1:4000", "127.0.0.1:5173", "headscale.example.com", "api.example.com", "console.example.com", "apps.acme.test", "console_site"} {
		assert.NotContains(t, caddy, gone)
	}
	assert.Contains(t, caddy, "ask http://100.64.0.1:4000/api/v1/internal/ondemand-tls-check")
	assert.Contains(t, caddy, "*.example.com {")
	assert.Contains(t, caddy, "*.internal.example.com {\n    bind 100.64.0.2")

	assert.NotContains(t, files, "coredns/zones/example.com")
	assert.Contains(t, files, "coredns/zones/_acme-challenge.example.com")
	assert.Contains(t, files, "coredns/zones/_acme-challenge.internal.example.com")
	assert.NotContains(t, files["coredns/Corefile"], "\nexample.com:53")
}

// The API is named exactly when the platform runs elsewhere, and only as an
// address and port: it is written into the Caddyfile as it is.
func TestThePlatformsAPIIsAnAddressOnTheMesh(t *testing.T) {
	base := elsewhere(snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true)))
	require.NoError(t, base.Validate())
	for _, bad := range []string{"", "https://100.64.0.1:4000", "http://brain.example.com:4000", "http://100.64.0.1", "http://100.64.0.1:4000/x", "http://100.64.0.1:4000 {", "http://u@100.64.0.1:4000"} {
		s := base
		s.PlatformAPI = bad
		assert.Error(t, s.Validate(), "%q", bad)
	}
	gateway := snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true))
	gateway.PlatformAPI = "http://100.64.0.1:4000"
	assert.Error(t, gateway.Validate(), "a gateway's own API is on the loopback")
}

// Moving the primary moves where Headscale says it lives, and nothing that
// would rename a node.
func TestMovingThePrimaryKeepsTheMeshDomainAndTheOldPlatformNames(t *testing.T) {
	snap := snapshot(
		hostagent.EdgeDomain{BaseDomain: "old.test", InternalSubdomain: "internal", DNSMode: hostagent.EdgeDNSDelegation, ServesPlatform: true},
		domain("new.test", hostagent.EdgeDNSDelegation, true),
	)
	snap.MeshDomain = "mesh.old.test"
	files, err := Render(snap)
	require.NoError(t, err)

	hs := files[HeadscaleConfig]
	assert.Contains(t, hs, "server_url: https://headscale.new.test")
	assert.Contains(t, hs, "base_domain: mesh.old.test", "node names must not change when the primary moves")

	caddy := withoutComments(files["caddy/Caddyfile"])
	for _, host := range []string{"console.new.test", "headscale.new.test", "console.old.test", "headscale.old.test", "api.old.test"} {
		assert.Contains(t, caddy, host+" {", "%s must be served: the console in use and every worker's control URL depend on it", host)
	}
}

// A domain that was never primary serves no platform names.
func TestAnOrdinaryBaseDomainServesNoPlatformNames(t *testing.T) {
	files, err := Render(snapshot(
		domain("example.com", hostagent.EdgeDNSDelegation, true),
		domain("second.test", hostagent.EdgeDNSOnDemand, false),
	))
	require.NoError(t, err)
	caddy := withoutComments(files["caddy/Caddyfile"])
	assert.NotContains(t, caddy, "console.second.test")
	assert.NotContains(t, caddy, "headscale.second.test")
}

// Ties the generated Headscale config to the template it replaced, frozen in
// testdata/retired. For a single domain it must be the same file apart from
// comments - it is what every existing gateway's mesh runs on, and a stray
// difference here is a control plane that behaves differently after an upgrade.
// Checked against pnath-5-rt's live file on 2026-09-23 as well.
func TestRenderReproducesTheShippedHeadscaleConfig(t *testing.T) {
	shipped, err := os.ReadFile(filepath.Join("testdata", "retired", "headscale.yaml"))
	require.NoError(t, err)
	expanded := strings.ReplaceAll(string(shipped), "${DOMAIN}", "example.com")

	files, err := Render(snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true)))
	require.NoError(t, err)

	strip := func(s string) string {
		var out []string
		for _, l := range strings.Split(s, "\n") {
			l = strings.TrimRight(l, " \t")
			if t := strings.TrimSpace(l); t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			out = append(out, l)
		}
		return strings.Join(out, "\n")
	}
	// The one difference on purpose: Headscale keeps its access policy in its
	// database, where the API sets it. With none set it lets every machine
	// reach every other, as the retired file did.
	rendered := strings.Replace(strip(files[HeadscaleConfig]), "policy:\n  mode: database\n", "", 1)
	assert.Equal(t, strip(expanded), rendered)
}

// A gateway whose proxy and Headscale moved off their default ports - because
// a server being migrated already had something there - has Caddy forward to
// the ports they actually use, and nowhere to the defaults.
func TestRenderForwardsToTheChosenLoopbackPorts(t *testing.T) {
	snap := snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true))
	snap.ProxyPort, snap.HeadscalePort = 18081, 18085
	files, err := Render(snap)
	require.NoError(t, err)
	caddy := string(files["caddy/Caddyfile"])
	assert.Contains(t, caddy, "reverse_proxy 127.0.0.1:18081")
	assert.Contains(t, caddy, "reverse_proxy 127.0.0.1:18085")
	assert.NotContains(t, caddy, "127.0.0.1:8081")
	assert.NotContains(t, caddy, "127.0.0.1:8085")
}

// A device whose Tailscale app asks to join is sent to the console, where the
// person signs in: on every domain that serves Headscale, and on the local
// network.
func TestAJoiningDeviceIsSentToTheConsole(t *testing.T) {
	files, err := Render(snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true)))
	require.NoError(t, err)
	const match = "@join path_regexp join ^/register/([A-Za-z0-9_-]{16,64})$\n"
	assert.Contains(t, files["caddy/Caddyfile"], match+"    redir @join https://console.example.com/join-phone?key={re.join.1} 302")

	files, err = Render(local())
	require.NoError(t, err)
	assert.Contains(t, files["caddy/Caddyfile"], match+"    redir @join https://{host}/join-phone?key={re.join.1} 302")
}

// An edition's own door is served as the console is, with its own name in
// DNS and a certificate as the console's is obtained.
func TestConsoleNamesAreServedAsTheConsole(t *testing.T) {
	snap := snapshot(domain("example.com", hostagent.EdgeDNSDelegation, true))
	snap.ConsoleNames = []string{"apps"}
	files, err := Render(snap)
	require.NoError(t, err)

	assert.Contains(t, files["caddy/Caddyfile"], "console.example.com, apps.example.com {")
	zone := files["coredns/zones/example.com"]
	assert.Regexp(t, `(?m)^apps\s+IN A\s+`, zone)
	assert.Regexp(t, `(?m)^_acme-challenge\.apps\s+IN CNAME\s+_acme-challenge\.example\.com\.$`, zone)

	snap = snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true))
	snap.ConsoleNames = []string{"apps"}
	files, err = Render(snap)
	require.NoError(t, err)
	assert.Contains(t, files["caddy/Caddyfile"], "console.example.com, apps.example.com {\n    tls force_automate")
}

// A reserved domain's bare name leads to its door where control is proved
// through DNS, and is left alone where it is not: an HTTP challenge would keep
// failing for a bare name that points at a site elsewhere. Without doors, as
// in Community, nothing changes.
func TestABareReservedDomainLeadsToItsDoor(t *testing.T) {
	block := "\nacme.example.com {\n"
	for _, c := range []struct {
		name string
		d    hostagent.EdgeDomain
		want bool
	}{
		{"delegated", reserved(domain("acme.example.com", hostagent.EdgeDNSDelegation, false)), true},
		{"through a provider", reserved(withProvider(domain("acme.example.com", hostagent.EdgeDNSOnDemand, false))), true},
		{"on demand by hand", reserved(domain("acme.example.com", hostagent.EdgeDNSOnDemand, false)), false},
		{"not reserved", withProvider(domain("acme.example.com", hostagent.EdgeDNSOnDemand, false)), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			snap := withConsoleNames(snapshot(domain("pool.example.com", hostagent.EdgeDNSOnDemand, true), c.d), "apps")
			files, err := Render(snap)
			require.NoError(t, err)
			caddy := files["caddy/Caddyfile"]
			assert.Equal(t, c.want, strings.Contains(caddy, block))
			if c.want {
				assert.Contains(t, caddy, "redir https://apps.acme.example.com{uri} 302")
			}

			snap.ConsoleNames = nil
			files, err = Render(snap)
			require.NoError(t, err)
			assert.NotContains(t, files["caddy/Caddyfile"], block, "no doors, no change")
		})
	}
}

// A project's door is served as the console is, on the domains that serve the
// platform, with a certificate of its own in either DNS mode and no zone
// record: one would make the project's slug a name the wildcard stops
// answering.
func TestProjectConsoleNamesAreServedAsTheConsole(t *testing.T) {
	snap := snapshot(
		domain("example.com", hostagent.EdgeDNSDelegation, true),
		domain("second.test", hostagent.EdgeDNSOnDemand, false),
	)
	snap.ProjectConsoleNames = []string{"apps.shop", "apps.team-tracker"}
	files, err := Render(snap)
	require.NoError(t, err)

	caddy := files["caddy/Caddyfile"]
	assert.Contains(t, caddy, "apps.shop.example.com, apps.team-tracker.example.com {\n    tls force_automate\n    import console_site\n}")
	assert.NotContains(t, caddy, "apps.shop.second.test", "a domain that does not serve the platform serves no project's door")
	assert.NotContains(t, files["coredns/zones/example.com"], "shop")
}

// The relay mode reaches Headscale's configuration alone: Caddy already
// proxies headscale.<domain> to Headscale, which serves the relay at /derp on
// the same name and port, and CoreDNS has nothing to answer for it.
func TestTheRelayModeChangesOnlyHeadscale(t *testing.T) {
	base := snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true))
	plain, err := Render(base)
	require.NoError(t, err)
	for _, mode := range []string{hostagent.EdgeRelayOwn, hostagent.EdgeRelayOwnOnly} {
		files, err := Render(withRelay(base, mode))
		require.NoError(t, err)
		for _, p := range files.Paths() {
			if p == HeadscaleConfig {
				assert.NotEqual(t, plain[p], files[p], "%s: Headscale must run its relay", mode)
				assert.Contains(t, files[p], "verify_clients: true")
				assert.Contains(t, files[p], "ipv4: 203.0.113.10")
				continue
			}
			assert.Equal(t, plain[p], files[p], "%s: %s changed", mode, p)
		}
	}
}

// A local install's relay is on its LAN address and is the only one,
// whatever the relay mode says: it has no public address to advertise.
func TestALocalInstallKeepsItsOwnRelayWhateverTheMode(t *testing.T) {
	plain, err := Render(local())
	require.NoError(t, err)
	for _, mode := range []string{hostagent.EdgeRelayOwn, hostagent.EdgeRelayOwnOnly} {
		files, err := Render(withRelay(local(), mode))
		require.NoError(t, err)
		assert.Equal(t, plain[HeadscaleConfig], files[HeadscaleConfig], mode)
	}
}

func TestTheOwnRelayNeedsAnIPv4PublicAddress(t *testing.T) {
	snap := withRelay(snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true)), hostagent.EdgeRelayOwn)
	snap.PublicIP = "2001:db8::1"
	_, err := Render(snap)
	require.Error(t, err)

	_, err = Render(withRelay(snapshot(domain("example.com", hostagent.EdgeDNSOnDemand, true)), "tailscale"))
	require.Error(t, err, "an unknown relay mode is refused")
}
