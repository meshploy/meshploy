package config

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/meshploy/packages/hostagent"
)

type Config struct {
	DatabaseURL   string
	APIPort       int
	HeadscaleURL  string
	HeadscaleKey  string
	HeadscaleUser string // HEADSCALE_USER  Headscale user preauth keys are created under (default: "meshploy")
	// DNSMode is how this gateway gets certificates: "delegation" when it runs
	// its own authoritative DNS and takes a wildcard by DNS-01, "ondemand" when
	// DNS stays with the operator's provider and Caddy issues per hostname.
	// It changes what an internal route can be promised, so the console needs
	// it. "local" is an install with no domain, on a local network. Written by
	// install.sh; anything unrecognised is treated as the default, since an
	// old server predates the variable entirely.
	DNSMode string
	// LAN is how a local install is reached on its network (LAN_IP, LAN_NAME,
	// LAN_HEADSCALE_PORT), nil when the installer recorded none. The edge
	// serves it while any domain is local.
	LAN           *hostagent.EdgeLAN
	JWTSecret     string
	EncryptionKey string

	APIBaseURL  string // API_BASE_URL    e.g. https://api.meshploy.io  (defaults to http://localhost:4000)
	FrontendURL string // FRONTEND_URL    e.g. http://localhost:5173   (defaults to http://localhost:5173)

	// Kubernetes - optional; build+deploy features require K3s connectivity.
	KubeconfigPath string // KUBECONFIG      path to kubeconfig file; empty = in-cluster config
	K3sServerURL   string // K3S_SERVER_URL  override k3s API server URL (e.g. when running in Docker)
	BuilderImage   string // BUILDER_IMAGE   override the builder container image
	FetcherImage   string // FETCHER_IMAGE   override the image that downloads models
	// BuildCacheLimitGB caps each project's build cache: after every build the
	// builder trims it back under this. BUILD_CACHE_LIMIT_GB; default 5, 0 = no cap.
	BuildCacheLimitGB int
	K3sToken          string // K3S_TOKEN       node token for workers to join the cluster

	// TLS handling for K3S_SERVER_URL. The rewrite breaks hostname verification
	// because the cluster certificate is not issued for the rewritten address,
	// so the name to verify against is pinned instead of dropping verification.
	K3sTLSServerName string // K3S_TLS_SERVER_NAME  empty = k8s.DefaultTLSServerName
	K3sSkipTLSVerify bool   // K3S_SKIP_TLS_VERIFY  escape hatch; disables authentication of the connection
	// ClusterAgent is set when this API reaches its cluster only through a
	// cluster agent on the cluster's server (CLUSTER_AGENT). It then holds no
	// kubeconfig, accepts that agent's registration, and does no cluster work
	// until one is registered. Unset, it never accepts one.
	ClusterAgent bool
	// PlatformURLs are the platform's addresses when they are not names on
	// the primary domain (PLATFORM_URLS: console=https://...,api=...,
	// headscale=...): where an API runs apart from its cluster, its
	// operator's names for it. A name not listed follows the primary.
	PlatformURLs map[string]string

	// Gateway seeding - set by install.sh on master nodes.
	// When present, the first user to register gets a gateway node + domain pre-created.
	Domain          string // DOMAIN           base domain (e.g. meshp.example.com)
	GatewayIP       string // MESH_IP          WireGuard IP of the gateway node
	GatewayHostname string // GATEWAY_HOSTNAME hostname of the gateway server
	PublicIP        string // PUBLIC_IP        public internet IP of the gateway (for DNS instructions)
	HostGatewayIP   string // HOST_GATEWAY_IP  Docker bridge gateway IP — used to reach node_exporter from within the API container

	// Firewall state as install.sh observed it on the host, and when it looked.
	// The API container mounts four read-only files and has no Docker socket, so
	// it cannot inspect the host firewall itself; recording the installer's
	// finding is the only way the console can know.
	//
	// Empty means "never recorded" - a dev box, or an older gateway - and is
	// reported as unknown rather than as a problem.
	// The value is a point-in-time observation, not live state: install.sh
	// rewrites .env on every run, so a re-install or server-upgrade refreshes it.
	FirewallState     string // FIREWALL_STATE       none | ufw | firewalld
	NodePortAddresses string // NODEPORT_ADDRESSES  CIDR kube-proxy binds NodePorts to; empty = every interface
	FirewallCheckedAt string // FIREWALL_CHECKED_AT  RFC3339 UTC

	// UpgradeDir is where the console and the host-side updater meet (see
	// `meshploy updater`). docker-compose mounts its inbox/ read-write and its
	// state/ read-only: the API can queue an upgrade but never run one. A
	// directory that does not exist means the updater is not set up, which is
	// what a local API sees.
	UpgradeDir string // UPGRADE_DIR  (default: /var/lib/meshploy/upgrade)

	// HostDir is where the host agent reports (see `meshploy host`), mounted
	// read-only. Missing reports mean the agent is not running, and the console
	// says the host could not be checked.
	HostDir string // HOST_DIR  (default: /var/lib/meshploy/host)

	// SetupToken gates the very first registration. install.sh generates one and
	// prints it once, so claiming a fresh gateway needs something only whoever
	// ran the installer has seen.
	//
	// Empty disables the check, which keeps `go run main.go` and any pre-existing
	// install working. That is deliberate rather than a hole: the token only ever
	// guards the window when a server has no users at all, and an install that
	// already has an owner refuses registration outright.
	SetupToken string // SETUP_TOKEN

	// SignInLinkKey lets whoever holds it make one-time links that sign a person
	// in to the console without their password or second factor: an operator
	// opening a workspace for its owner, as Cloud's account plane does. It is
	// as strong as the database itself, so it lives where the database's
	// password does. Empty (the default) turns the links off.
	SignInLinkKey string // SIGN_IN_LINK_KEY

	// FleetToken is a link token (mflt-) the install redeems by itself at
	// start while it is not linked: how an operator that runs installs for
	// people, as Meshploy Cloud does, links each one as it is made.
	FleetToken string // FLEET_TOKEN

	// MachineLimit and PeopleLimit cap each organisation's machines that run
	// apps and its people, for an operator who runs installs for other
	// people and sells them by size. Zero (the default) is no limit.
	MachineLimit int // MACHINE_LIMIT
	PeopleLimit  int // PEOPLE_LIMIT

	// MeshPool keeps connected machines apart on an install whose operator
	// hosts many people's projects side by side, people who do not trust each
	// other: the mesh policy gives a connected machine the gateway alone, and
	// the gateway reaches it only on the ports it shares. Off (the default)
	// for an install whose organisations are its own people.
	MeshPool bool // MESH_POOL

	// AgentDeletesProjects lets an agent's key delete a project in production,
	// which otherwise takes a person who confirmed it is them: for an operator
	// whose program makes and deletes projects for the people it hosts.
	AgentDeletesProjects bool // AGENT_DELETES_PROJECTS

	// MeshRelay is which relays the mesh's machines are handed when they
	// cannot reach each other directly: hostagent.EdgeRelayTailscale (empty,
	// Tailscale's public ones), EdgeRelayOwn or EdgeRelayOwnOnly (the
	// gateway's, with Tailscale's as a fallback or alone). It goes into the
	// edge snapshot, and the Mesh page shows it.
	MeshRelay string // MESH_RELAY

	// Built-in registry - set when docker-compose includes the registry:2 service.
	// Format: <host>:<port>, e.g. "100.64.0.1:5000" (mesh IP of gateway).
	// When set, a registry_integrations row is auto-seeded for every org on startup.
	BuiltinRegistryEndpoint string // BUILTIN_REGISTRY_ENDPOINT

	// TemplateDir is a local directory of one-click templates (<dir>/<id>/...).
	// When set it overrides the remote catalog - used for local dev, offline, or
	// air-gapped installs. Empty = fetch the catalog from TemplateRepo.
	TemplateDir string // TEMPLATE_DIR

	// TemplateRepo is the GitHub "owner/repo" the one-click catalog is fetched
	// from when TemplateDir is unset. TemplateRepoRef is the git ref (branch/tag)
	// and TemplateRefreshInterval how often the in-memory cache is refreshed.
	TemplateRepo            string        // TEMPLATE_REPO             (default: meshploy/meshploy-templates)
	TemplateRepoRef         string        // TEMPLATE_REPO_REF         (default: main)
	TemplateRefreshInterval time.Duration // TEMPLATE_REFRESH_INTERVAL (default: 1h)
}

func Load() (*Config, error) {
	var missing []string

	require := func(key string) string {
		v := os.Getenv(key)
		if v == "" {
			missing = append(missing, key)
		}
		return v
	}

	port, _ := strconv.Atoi(os.Getenv("API_PORT"))
	if port == 0 {
		port = 4000
	}

	apiBase := os.Getenv("API_BASE_URL")
	if apiBase == "" {
		apiBase = "http://localhost:4000"
	}
	frontendURL := os.Getenv("FRONTEND_URL")
	if frontendURL == "" {
		frontendURL = "http://localhost:5173"
	}

	cfg := &Config{
		DatabaseURL:  require("DATABASE_URL"),
		APIPort:      port,
		HeadscaleURL: os.Getenv("HEADSCALE_URL"),
		HeadscaleKey: os.Getenv("HEADSCALE_API_KEY"),
		DNSMode: func() string {
			switch m := os.Getenv("DNS_MODE"); m {
			case "ondemand", "local":
				return m
			}
			return "delegation"
		}(),
		HeadscaleUser: func() string {
			if v := os.Getenv("HEADSCALE_USER"); v != "" {
				return v
			}
			return "meshploy"
		}(),
		SetupToken:    os.Getenv("SETUP_TOKEN"),
		SignInLinkKey: os.Getenv("SIGN_IN_LINK_KEY"),
		FleetToken:    os.Getenv("FLEET_TOKEN"),
		MachineLimit:  envCount("MACHINE_LIMIT"),
		PeopleLimit:   envCount("PEOPLE_LIMIT"),
		MeshPool:      envBool("MESH_POOL"),
		JWTSecret:     require("JWT_SECRET"),
		EncryptionKey: require("ENCRYPTION_KEY"),

		APIBaseURL:  apiBase,
		FrontendURL: frontendURL,

		KubeconfigPath: os.Getenv("KUBECONFIG"),
		K3sServerURL:   os.Getenv("K3S_SERVER_URL"),
		BuilderImage:   os.Getenv("BUILDER_IMAGE"),
		FetcherImage:   os.Getenv("FETCHER_IMAGE"),
		BuildCacheLimitGB: func() int {
			v := strings.TrimSpace(os.Getenv("BUILD_CACHE_LIMIT_GB"))
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				return n
			}
			return 5
		}(),
		K3sToken: os.Getenv("K3S_TOKEN"),

		K3sTLSServerName: os.Getenv("K3S_TLS_SERVER_NAME"),
		K3sSkipTLSVerify: envBool("K3S_SKIP_TLS_VERIFY"),
		ClusterAgent:     envBool("CLUSTER_AGENT"),
		PlatformURLs:     parsePlatformURLs(os.Getenv("PLATFORM_URLS")),
		LAN:              hostagent.EdgeLANFrom(os.Getenv),

		Domain:          os.Getenv("DOMAIN"),
		GatewayIP:       os.Getenv("MESH_IP"),
		GatewayHostname: os.Getenv("GATEWAY_HOSTNAME"),
		PublicIP:        os.Getenv("PUBLIC_IP"),
		HostGatewayIP:   os.Getenv("HOST_GATEWAY_IP"),

		FirewallState:     os.Getenv("FIREWALL_STATE"),
		NodePortAddresses: os.Getenv("NODEPORT_ADDRESSES"),
		FirewallCheckedAt: os.Getenv("FIREWALL_CHECKED_AT"),

		UpgradeDir: func() string {
			if v := os.Getenv("UPGRADE_DIR"); v != "" {
				return v
			}
			return "/var/lib/meshploy/upgrade"
		}(),
		HostDir: func() string {
			if v := os.Getenv("HOST_DIR"); v != "" {
				return v
			}
			return "/var/lib/meshploy/host"
		}(),

		BuiltinRegistryEndpoint: os.Getenv("BUILTIN_REGISTRY_ENDPOINT"),
		TemplateDir:             os.Getenv("TEMPLATE_DIR"),
		TemplateRepo: func() string {
			if v := os.Getenv("TEMPLATE_REPO"); v != "" {
				return v
			}
			return "meshploy/meshploy-templates"
		}(),
		TemplateRepoRef: func() string {
			if v := os.Getenv("TEMPLATE_REPO_REF"); v != "" {
				return v
			}
			return "main"
		}(),
		TemplateRefreshInterval: func() time.Duration {
			if d, err := time.ParseDuration(os.Getenv("TEMPLATE_REFRESH_INTERVAL")); err == nil && d > 0 {
				return d
			}
			return time.Hour
		}(),

		AgentDeletesProjects: envBool("AGENT_DELETES_PROJECTS"),
	}

	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}

	relay, err := hostagent.EdgeRelayFrom(os.Getenv)
	if err != nil {
		return nil, err
	}
	cfg.MeshRelay = relay

	if len(cfg.EncryptionKey) != 32 {
		return nil, fmt.Errorf("ENCRYPTION_KEY must be exactly 32 bytes (got %d) — use a 32-character random string", len(cfg.EncryptionKey))
	}

	return cfg, nil
}

// envCount reads a count from an environment variable: unset, empty or not
// a number above zero is zero.
func envCount(key string) int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// envBool reads a boolean environment variable. Anything strconv accepts as
// true ("1", "t", "true", "TRUE"…) enables it; unset, empty, or unparseable is
// false. Used for opt-in switches where the safe answer is "off".
func envBool(key string) bool {
	v, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(key)))
	return err == nil && v
}

// parsePlatformURLs reads PLATFORM_URLS: name=https://host pairs, comma
// separated. A pair that is not one is left out, and logged.
func parsePlatformURLs(v string) map[string]string {
	out := map[string]string{}
	for _, pair := range strings.Split(v, ",") {
		name, u, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if pair == "" {
			continue
		}
		if !ok || name == "" || !strings.HasPrefix(u, "https://") || strings.ContainsAny(u[len("https://"):], "/?#") {
			log.Printf("PLATFORM_URLS: %q is not name=https://host; left out", pair)
			continue
		}
		out[strings.TrimSpace(name)] = strings.TrimSpace(u)
	}
	return out
}

// Relay modes the Mesh page names: the one in use, as machines see it.
const (
	RelayInUseTailscale = "tailscale"
	RelayInUseOwn       = "own"
	RelayInUseOwnOnly   = "own-only"
)

// RelayInUse is the relay mode machines on this install are handed. A local
// install runs its own relay on its LAN address and no other, whatever
// MESH_RELAY says, as its Headscale configuration is rendered.
func (c *Config) RelayInUse() string {
	if c.DNSMode == hostagent.EdgeDNSLocal {
		return RelayInUseOwnOnly
	}
	switch c.MeshRelay {
	case hostagent.EdgeRelayOwn:
		return RelayInUseOwn
	case hostagent.EdgeRelayOwnOnly:
		return RelayInUseOwnOnly
	}
	return RelayInUseTailscale
}
