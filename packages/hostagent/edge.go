package hostagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The edge snapshot is what the gateway's Caddy and CoreDNS configuration is
// generated from: the set of base domains this server answers for, and the two
// addresses they are served on.
//
// It exists as a file rather than a query because the generator must not need
// the database. It runs at install, before Postgres exists, and during
// `server-upgrade`, while Postgres is restarting - and the host agent has
// never held a database connection by design. The API writes a snapshot
// whenever the set changes; everything downstream renders from the last one on
// disk.

// EdgeDomain is one base domain, as the edge configuration needs it.
type EdgeDomain struct {
	BaseDomain string `json:"base_domain"`
	// InternalSubdomain is the label the mesh-only zone hangs off, "internal"
	// unless the domain says otherwise.
	InternalSubdomain string `json:"internal_subdomain"`
	// DNSMode is "delegation", "ondemand" or "local". It decides how this
	// domain's certificates are obtained, and it is per domain: a gateway can
	// serve one of each.
	DNSMode string `json:"dns_mode"`
	// Primary marks the domain whose platform subdomains actually serve -
	// console, api, headscale. Exactly one is expected.
	Primary bool `json:"primary"`
	// ServesPlatform keeps the platform subdomains serving on a domain that is
	// no longer primary. When the primary moves, the old one's console, api
	// and headscale names keep answering: somebody is using that console right
	// now, and every worker joined the mesh through that headscale name. They
	// stop only when the domain is retired and removed.
	ServesPlatform bool `json:"serves_platform,omitempty"`
	// DNSProvider, on an on-demand domain, is the provider account whose API
	// writes its records and answers its certificates' DNS challenges. Nil
	// when the operator keeps the records by hand.
	DNSProvider *EdgeDNSProvider `json:"dns_provider,omitempty"`
	// Project marks a domain reserved for one project. The console names an
	// edition registered (its doors, such as apps.) are served on it as the
	// console is, for that project alone; the platform's own names are not.
	Project bool `json:"project,omitempty"`
}

// EdgeDNSProvider names a connected DNS provider: its kind, and the ID its
// credential is kept under on the host. Never the credential itself - the
// snapshot is readable by the API and copied into state/.
type EdgeDNSProvider struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

// DNS provider kinds the edge can issue certificates through. Each is a Caddy
// DNS module of the same name in the gateway's Caddy image.
const EdgeDNSCloudflare = "cloudflare"

var edgeDNSProviderKinds = []string{EdgeDNSCloudflare}

// Platform reports whether the platform's own hostnames are served on this
// domain: always on the primary, and on a former primary until it goes.
func (d EdgeDomain) Platform() bool { return d.Primary || d.ServesPlatform }

// DNS modes a domain can be arranged in. The strings match db.DNSMode; this
// package has no database dependency, so they are repeated rather than imported.
//
// A local domain is a private name no public DNS knows (meshbox.internal): it
// is answered on the mesh alone and every certificate under it comes from
// Caddy's own authority, so an install with no domain and no public IP still
// has names for its platform and its apps. It needs the snapshot's LAN entry.
const (
	EdgeDNSDelegation = "delegation"
	EdgeDNSOnDemand   = "ondemand"
	EdgeDNSLocal      = "local"
)

// EdgeLAN is how a local install is reached before anything has joined its
// mesh: an address on the local network, and the name it announces there.
// The console and Headscale are served on it with certificates from Caddy's
// own authority; a machine joins the mesh through it, so it is Headscale's
// URL while the primary domain is local.
type EdgeLAN struct {
	// IP is the machine's address on the local network.
	IP string `json:"ip"`
	// Name is what it announces over mDNS, such as meshbox.local. Optional:
	// the address alone serves.
	Name string `json:"name,omitempty"`
	// HeadscalePort is where Headscale answers on that address, beside the
	// console on 443. Zero is 8443.
	HeadscalePort int `json:"headscale_port,omitempty"`
}

// EdgeLANFrom is the LAN entry an install recorded (LAN_IP, LAN_NAME,
// LAN_HEADSCALE_PORT in its .env), read through get; nil when it recorded no
// address. The API and the CLI's --from-env both read it, so they agree.
func EdgeLANFrom(get func(string) string) *EdgeLAN {
	ip := strings.TrimSpace(get("LAN_IP"))
	if ip == "" {
		return nil
	}
	port, _ := strconv.Atoi(strings.TrimSpace(get("LAN_HEADSCALE_PORT")))
	return &EdgeLAN{IP: ip, Name: strings.TrimSpace(get("LAN_NAME")), HeadscalePort: port}
}

// Relay modes: which DERP relays the mesh's machines are handed when they
// cannot reach each other directly. A relay carries only traffic WireGuard
// has already encrypted, so the choice is about whose servers that traffic
// crosses, and how near they are.
//
//   - EdgeRelayTailscale, the empty string, is Tailscale's public relays: no
//     relay runs here, and nothing about it is configured.
//   - EdgeRelayOwn is Headscale's embedded relay on this gateway, open only to
//     machines Headscale knows, with Tailscale's kept as a fallback.
//   - EdgeRelayOwnOnly is the gateway's relay alone, for an install where
//     nothing may relay outside it.
//
// A local install always runs its relay on its LAN address and nobody
// else's, whatever this says: it has no public address to advertise.
const (
	EdgeRelayTailscale = ""
	EdgeRelayOwn       = "own"
	EdgeRelayOwnOnly   = "own-only"
)

// EdgeRelayFrom is the relay mode an install recorded (MESH_RELAY in its
// .env), read through get. A value that is not a mode is an error rather than
// the default: an operator who asked for their own relay and mistyped it must
// not be left on someone else's without knowing. The API and the CLI's
// domain apply both read it, so they agree.
func EdgeRelayFrom(get func(string) string) (string, error) {
	v := strings.TrimSpace(get("MESH_RELAY"))
	if err := validEdgeRelay(v); err != nil {
		return "", fmt.Errorf("MESH_RELAY: %w", err)
	}
	return v, nil
}

func validEdgeRelay(v string) error {
	switch v {
	case EdgeRelayTailscale, EdgeRelayOwn, EdgeRelayOwnOnly:
		return nil
	}
	return fmt.Errorf("%q is not a relay mode: leave it empty for Tailscale's relays, or set %q or %q", v, EdgeRelayOwn, EdgeRelayOwnOnly)
}

// OwnRelay reports whether Headscale's embedded relay is rendered from Relay
// on a gateway with a public address: a relay mode is set and the primary is
// not local, which runs its own relay on the LAN regardless.
func (s EdgeSnapshot) OwnRelay() bool {
	if s.Relay == EdgeRelayTailscale || s.PlatformElsewhere {
		return false
	}
	p := s.Primary()
	return p != nil && p.DNSMode != EdgeDNSLocal
}

// HasLocal reports whether any of the snapshot's domains is local, which is
// when it needs a LAN entry.
func (s EdgeSnapshot) HasLocal() bool {
	for _, d := range s.Domains {
		if d.DNSMode == EdgeDNSLocal {
			return true
		}
	}
	return false
}

// HeadscalePortOrDefault is HeadscalePort, or 8443.
func (l EdgeLAN) HeadscalePortOrDefault() int {
	if l.HeadscalePort > 0 {
		return l.HeadscalePort
	}
	return 8443
}

// EdgeSnapshot is the generator's only input.
type EdgeSnapshot struct {
	Domains []EdgeDomain `json:"domains"`
	// PublicIP is what the public zones answer with and what CoreDNS binds for
	// them. MeshIP is the gateway's address on the WireGuard mesh.
	PublicIP  string    `json:"public_ip"`
	MeshIP    string    `json:"mesh_ip"`
	WrittenAt time.Time `json:"written_at"`
	// MeshDomain is the MagicDNS domain nodes are named under, <node>.<mesh
	// domain>. Pinned to the install's domain rather than following the
	// primary: moving it would rename every node in the mesh for no gain, and
	// MagicDNS names are answered by the node itself, so the domain does not
	// have to stay registered to keep working.
	MeshDomain string `json:"mesh_domain,omitempty"`
	// ProxyPort and HeadscalePort are the gateway's loopback ports for the
	// proxy and Headscale, which install.sh moves off their defaults when a
	// server already has something there. Facts of the host, not of the API:
	// the host fills them from its .env before rendering. Zero is the default.
	ProxyPort     int `json:"proxy_port,omitempty"`
	HeadscalePort int `json:"headscale_port,omitempty"`
	// ACMEEmail is the address certificate authorities know this gateway by,
	// a host fact like the ports (ACME_EMAIL in .env). Set, ZeroSSL becomes a
	// second issuer after Let's Encrypt, which it cannot be without one: its
	// ACME account is made for an address. Empty, Let's Encrypt alone.
	ACMEEmail string `json:"acme_email,omitempty"`
	// ConsoleNames are further platform subdomains served as the console
	// is, beside console.<domain>: an edition's own door onto the same web
	// app and API. Empty in Community.
	ConsoleNames []string `json:"console_names,omitempty"`
	// ProjectConsoleNames are served as the console is too, one per project
	// under a prefix an edition registered: "<prefix>.<project slug>",
	// beside <domain>. Empty in Community.
	ProjectConsoleNames []string `json:"project_console_names,omitempty"`
	// PlatformElsewhere is an edge whose API, console and Headscale run on
	// another machine, which reaches the cluster through its cluster agent.
	// Its Headscale configuration is that machine's to render, not this one's.
	PlatformElsewhere bool `json:"platform_elsewhere,omitempty"`
	// PlatformAPI is where that API answers on the mesh, http://<address>:<port>,
	// set exactly when PlatformElsewhere is: Caddy asks it before issuing a
	// certificate on demand, as a gateway asks its own API on the loopback.
	PlatformAPI string `json:"platform_api,omitempty"`
	// LAN is the local network entry of an install with a local domain:
	// required exactly when one of its domains is local.
	LAN *EdgeLAN `json:"lan,omitempty"`
	// Relay is the mesh's relay mode, EdgeRelayTailscale (empty), EdgeRelayOwn
	// or EdgeRelayOwnOnly. A fact of the host, like the loopback ports: the
	// host fills it from MESH_RELAY in its .env before rendering, since
	// Headscale and the STUN port it needs are both set up there.
	Relay string `json:"relay,omitempty"`
}

// LocalOnly reports whether every domain is local: an install with no public
// name at all, which must listen on nothing but the local network, the mesh
// and the loopback, and asks no public certificate authority for anything.
func (s EdgeSnapshot) LocalOnly() bool {
	if len(s.Domains) == 0 {
		return false
	}
	for _, d := range s.Domains {
		if d.DNSMode != EdgeDNSLocal {
			return false
		}
	}
	return true
}

// ProxyPortOrDefault is ProxyPort, or 8081.
func (s EdgeSnapshot) ProxyPortOrDefault() int {
	if s.ProxyPort > 0 {
		return s.ProxyPort
	}
	return 8081
}

// HeadscalePortOrDefault is HeadscalePort, or 8085.
func (s EdgeSnapshot) HeadscalePortOrDefault() int {
	if s.HeadscalePort > 0 {
		return s.HeadscalePort
	}
	return 8085
}

// MeshDomainOrDefault is MeshDomain, or mesh.<primary> for a snapshot that
// does not say.
func (s EdgeSnapshot) MeshDomainOrDefault() string {
	if s.MeshDomain != "" {
		return s.MeshDomain
	}
	if p := s.Primary(); p != nil {
		return "mesh." + p.BaseDomain
	}
	return ""
}

// Two snapshots, and the direction of writing is what separates them.
//
//   - EdgeDesiredFile is what the API wants served. It is in inbox/, the one
//     place the API can write, and leaving one there changes nothing by itself:
//     a domain.apply request is what asks for it to be put in service.
//   - EdgeSnapshotFile is what is actually installed, written by whoever
//     applied it. It is in state/, which the API mounts read-only, so the API
//     can see what the gateway is serving but cannot claim it served something
//     else.
//
// install.sh and `server-upgrade` read the installed one, because they run
// where no database is reachable and it is the record of what this gateway was
// last told to serve.
const (
	EdgeDesiredFile  = "inbox/edge.json"
	EdgeSnapshotFile = "state/edge.json"
)

// DNSCredentialsFile is where the API leaves the tokens of the DNS providers
// the desired snapshot names, by provider ID. The domain.apply that puts the
// snapshot in service takes it, writes each token where Caddy reads it, and
// deletes it: the tokens never reach state/, and nothing reads this file
// twice.
const DNSCredentialsFile = "inbox/dns-credentials.json"

// DNSCredentials maps a DNS provider's ID to its API token.
type DNSCredentials map[string]string

// MaxEdgeSnapshotBytes bounds the file. A gateway has a handful of base
// domains; anything approaching this is not a snapshot.
const MaxEdgeSnapshotBytes = 256 << 10

// Primary returns the domain the platform's own hostnames are served on, or
// nil when the snapshot names none.
func (s EdgeSnapshot) Primary() *EdgeDomain {
	for i := range s.Domains {
		if s.Domains[i].Primary {
			return &s.Domains[i]
		}
	}
	return nil
}

// Validate rejects a snapshot that could not produce a working edge.
//
// The agent trusts nothing about a file the API wrote beyond its shape: a
// domain name that is really a Caddy directive, or a second primary, would be
// rendered straight into the configuration of the thing that serves this
// machine.
func (s EdgeSnapshot) Validate() error {
	if len(s.Domains) == 0 {
		return errors.New("edge snapshot names no domains")
	}
	if s.MeshIP == "" {
		return errors.New("edge snapshot is missing the mesh address")
	}
	// A local-only install has no public address: nothing it serves is
	// answered from the internet.
	if s.PublicIP == "" && !s.LocalOnly() {
		return errors.New("edge snapshot is missing the public address")
	}
	primaries := 0
	hasLocal := false
	seen := map[string]bool{}
	for _, d := range s.Domains {
		if err := validEdgeName(d.BaseDomain); err != nil {
			return fmt.Errorf("base domain %q: %w", d.BaseDomain, err)
		}
		// A single label cannot be delegated and cannot hold a public
		// certificate, so it is not a base domain whatever else it is.
		if !strings.Contains(d.BaseDomain, ".") {
			return fmt.Errorf("base domain %q has no dot in it", d.BaseDomain)
		}
		if err := validEdgeName(d.InternalSubdomain); err != nil {
			return fmt.Errorf("internal subdomain %q: %w", d.InternalSubdomain, err)
		}
		if strings.Contains(d.InternalSubdomain, ".") {
			return fmt.Errorf("internal subdomain %q must be a single label", d.InternalSubdomain)
		}
		switch d.DNSMode {
		case EdgeDNSDelegation, EdgeDNSOnDemand:
		case EdgeDNSLocal:
			hasLocal = true
		default:
			return fmt.Errorf("domain %s: unknown DNS mode %q", d.BaseDomain, d.DNSMode)
		}
		if p := d.DNSProvider; p != nil {
			// Only an on-demand domain: a delegated one answers its own
			// challenges from the zones served here.
			if d.DNSMode != EdgeDNSOnDemand {
				return fmt.Errorf("domain %s: a DNS provider is for an on-demand domain only", d.BaseDomain)
			}
			if !slices.Contains(edgeDNSProviderKinds, p.Kind) {
				return fmt.Errorf("domain %s: unknown DNS provider kind %q", d.BaseDomain, p.Kind)
			}
			// The ID becomes a file name on the host and a path in the
			// Caddyfile, so it must be exactly a UUID.
			if !uuidPattern.MatchString(p.ID) {
				return fmt.Errorf("domain %s: DNS provider ID %q is not a UUID", d.BaseDomain, p.ID)
			}
		}
		if d.Project && d.Platform() {
			return fmt.Errorf("domain %s: the platform's names are served on it, so it cannot be one project's", d.BaseDomain)
		}
		if seen[d.BaseDomain] {
			return fmt.Errorf("domain %s appears twice", d.BaseDomain)
		}
		seen[d.BaseDomain] = true
		if d.Primary {
			primaries++
		}
	}
	if primaries != 1 {
		return fmt.Errorf("edge snapshot names %d primary domains, want exactly 1", primaries)
	}
	if hasLocal != (s.LAN != nil) {
		return errors.New("edge snapshot names a LAN entry exactly when one of its domains is local")
	}
	if s.LAN != nil {
		if err := s.LAN.validate(); err != nil {
			return fmt.Errorf("LAN entry: %w", err)
		}
		if s.PlatformElsewhere {
			return errors.New("a local install runs its platform on the same machine")
		}
	}
	for _, n := range s.ConsoleNames {
		// Written into the Caddyfile and the zones as it is: one plain label,
		// never a name the platform already serves.
		if err := validEdgeName(n); err != nil || strings.Contains(n, ".") {
			return fmt.Errorf("console name %q must be a single label", n)
		}
		switch n {
		case "console", "api", "headscale", "ns1", s.Primary().InternalSubdomain:
			return fmt.Errorf("console name %q is already one of the platform's", n)
		}
	}
	internal := map[string]bool{}
	for _, d := range s.Domains {
		internal[d.InternalSubdomain] = true
	}
	projectNames := map[string]bool{}
	for _, n := range s.ProjectConsoleNames {
		// Two plain labels, prefix and slug. A slug that is a domain's internal
		// label would put the name inside the mesh-only zone.
		_, slug, ok := strings.Cut(n, ".")
		if err := validEdgeName(n); err != nil || !ok || strings.Contains(slug, ".") {
			return fmt.Errorf("project console name %q must be two labels", n)
		}
		if internal[slug] {
			return fmt.Errorf("project console name %q is inside a zone the platform serves", n)
		}
		if projectNames[n] {
			return fmt.Errorf("project console name %q appears twice", n)
		}
		projectNames[n] = true
	}
	if s.ACMEEmail != "" && !acmeEmailPattern.MatchString(s.ACMEEmail) {
		// Written into the Caddyfile's global options as it is.
		return fmt.Errorf("ACME email %q is not an email address", s.ACMEEmail)
	}
	if s.MeshDomain != "" {
		if err := validEdgeName(s.MeshDomain); err != nil {
			return fmt.Errorf("mesh domain %q: %w", s.MeshDomain, err)
		}
	}
	if s.PlatformElsewhere != (s.PlatformAPI != "") {
		return errors.New("edge snapshot names the platform's API exactly when the platform runs elsewhere")
	}
	if s.PlatformAPI != "" {
		if err := validPlatformAPI(s.PlatformAPI); err != nil {
			return fmt.Errorf("platform API %q: %w", s.PlatformAPI, err)
		}
	}
	if err := validEdgeRelay(s.Relay); err != nil {
		return fmt.Errorf("relay: %w", err)
	}
	// The relay is advertised to every machine at the public address, which
	// Headscale takes as an IPv4 address and nothing else.
	if s.OwnRelay() {
		if ip := net.ParseIP(s.PublicIP); ip == nil || ip.To4() == nil {
			return fmt.Errorf("the gateway's own relay is advertised at its public address, and %q is not an IPv4 address", s.PublicIP)
		}
	}
	return nil
}

// validate checks what is written into the Caddyfile and Headscale's URL as
// it is: an IPv4 address, a .local name and a port that is neither 80 nor 443.
func (l EdgeLAN) validate() error {
	ip := net.ParseIP(l.IP)
	if ip == nil || ip.To4() == nil {
		return fmt.Errorf("address %q is not an IPv4 address", l.IP)
	}
	if l.Name != "" {
		if err := validEdgeName(l.Name); err != nil {
			return fmt.Errorf("name %q: %w", l.Name, err)
		}
		if !strings.HasSuffix(l.Name, ".local") {
			return fmt.Errorf("name %q is not a .local name", l.Name)
		}
	}
	if p := l.HeadscalePort; p != 0 && (p < 1 || p > 65535 || p == 80 || p == 443) {
		return fmt.Errorf("Headscale port %d is not usable", p)
	}
	return nil
}

// validPlatformAPI allows http://<IP>:<port> and nothing more: it is written
// into the Caddyfile as it is, and the API is reached over the mesh, by
// address.
func validPlatformAPI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return errors.New("must be http://<address>:<port>")
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return errors.New("must name a port")
	}
	if net.ParseIP(host) == nil {
		return errors.New("must be an address, not a name")
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return errors.New("has no valid port")
	}
	return nil
}

var acmeEmailPattern = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// validEdgeName allows only what a hostname may hold, label by label.
//
// Everything that reads a generated file - Caddy, CoreDNS, a zone parser -
// takes whitespace, braces, semicolons and newlines as syntax, so a name
// carrying any of them is refused rather than escaped. Escaping would mean
// knowing three quoting rules and getting all of them right; refusing needs
// only this, and no legitimate domain is turned away by it.
func validEdgeName(name string) error {
	if name == "" {
		return errors.New("is empty")
	}
	if len(name) > 253 {
		return errors.New("is too long")
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" {
			return errors.New("has an empty label")
		}
		if len(label) > 63 {
			return errors.New("has a label over 63 characters")
		}
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return fmt.Errorf("has a label %q that starts or ends with a hyphen", label)
		}
		for _, r := range label {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			default:
				return fmt.Errorf("contains %q, which is not allowed in a hostname", r)
			}
		}
	}
	return nil
}

// Sorted returns the domains in the order they should be rendered: the primary
// first, then alphabetically.
//
// Generated output has to be stable, because the generator compares what it
// rendered with what is on disk and does nothing when they match. Ordering that
// followed the database's row order would rewrite the files, and reload Caddy,
// for no change at all.
func (s EdgeSnapshot) Sorted() []EdgeDomain {
	out := append([]EdgeDomain(nil), s.Domains...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Primary != out[j].Primary {
			return out[i].Primary
		}
		return out[i].BaseDomain < out[j].BaseDomain
	})
	return out
}

// ReadDesiredEdgeSnapshot loads what the API asked to be served, or reports
// an error wrapping fs.ErrNotExist when it has asked for nothing.
func ReadDesiredEdgeSnapshot(f Folder) (*EdgeSnapshot, error) {
	return readEdgeSnapshot(f, EdgeDesiredFile)
}

// WriteDesiredEdgeSnapshot records what should be served. Used by the API; it
// installs nothing on its own.
func WriteDesiredEdgeSnapshot(f Folder, snap EdgeSnapshot) error {
	data, err := encodeEdgeSnapshot(snap)
	if err != nil {
		return err
	}
	return f.Put(EdgeDesiredFile, data, false)
}

// ReadEdgeSnapshot loads the installed snapshot. A missing file is an error
// wrapping fs.ErrNotExist, which callers treat as "nothing has written one
// yet" rather than as a failure.
func ReadEdgeSnapshot(f Folder) (*EdgeSnapshot, error) {
	return readEdgeSnapshot(f, EdgeSnapshotFile)
}

func readEdgeSnapshot(f Folder, name string) (*EdgeSnapshot, error) {
	data, _, err := f.Read(name, MaxEdgeSnapshotBytes)
	if err != nil {
		return nil, err
	}
	return DecodeEdgeSnapshot(data)
}

// DecodeEdgeSnapshot reads a snapshot from a file's contents.
func DecodeEdgeSnapshot(data []byte) (*EdgeSnapshot, error) {
	if len(data) > MaxEdgeSnapshotBytes {
		return nil, fmt.Errorf("edge snapshot is %d bytes, over the %d limit", len(data), MaxEdgeSnapshotBytes)
	}
	var snap EdgeSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("edge snapshot is not readable: %w", err)
	}
	return &snap, nil
}

// encodeEdgeSnapshot validates a snapshot and writes it out, so an unusable
// one never reaches a file the generator reads.
func encodeEdgeSnapshot(snap EdgeSnapshot) ([]byte, error) {
	if err := snap.Validate(); err != nil {
		return nil, err
	}
	if snap.WrittenAt.IsZero() {
		snap.WrittenAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// WriteEdgeSnapshot replaces the installed snapshot. Used on the host, by
// whoever applied it.
func WriteEdgeSnapshot(hostDir string, snap EdgeSnapshot) error {
	data, err := encodeEdgeSnapshot(snap)
	if err != nil {
		return err
	}
	return Local(hostDir).Put(EdgeSnapshotFile, data, false)
}

// WriteDNSCredentials leaves the providers' tokens for the next domain.apply.
// Used by the API, readable by root only.
func WriteDNSCredentials(f Folder, creds DNSCredentials) error {
	if err := creds.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	return f.Put(DNSCredentialsFile, data, true)
}

// Validate checks that every key names a provider and every token is there.
func (c DNSCredentials) Validate() error {
	for id, token := range c {
		if !uuidPattern.MatchString(id) {
			return fmt.Errorf("DNS credentials name %q, which is not a provider ID", id)
		}
		if token == "" {
			return fmt.Errorf("DNS credentials give provider %s no token", id)
		}
	}
	return nil
}

// TakeDNSCredentials reads the tokens the API left and removes the file. No
// file is no credentials, not an error: an apply that names no new provider
// needs none, and the tokens already on the host stay where they are.
func TakeDNSCredentials(hostDir string) (DNSCredentials, error) {
	path := filepath.Join(hostDir, DNSCredentialsFile)
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Size() > MaxEdgeSnapshotBytes {
		_ = os.Remove(path)
		return nil, fmt.Errorf("DNS credentials file is %d bytes, over the %d limit", info.Size(), MaxEdgeSnapshotBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil {
		return nil, err
	}
	var creds DNSCredentials
	if err := json.Unmarshal(data, &creds); err != nil {
		return nil, fmt.Errorf("DNS credentials file is not readable: %w", err)
	}
	if err := creds.Validate(); err != nil {
		return nil, err
	}
	return creds, nil
}
