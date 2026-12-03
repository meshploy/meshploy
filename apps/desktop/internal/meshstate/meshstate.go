// Package meshstate reads which private network this computer is on, without
// administrator rights, so joining a space can say what it would leave.
//
// On Linux a space's mesh runs on Meshploy's own copy of Tailscale (its own
// daemon, interface meshploy0 and socket, installed by install.sh), beside
// any Tailscale the machine has: joining a space leaves only another space's
// mesh, and the machine's own Tailscale network stays connected. On a Mac
// and on Windows the join scripts use the system's Tailscale and reset it:
// joining leaves whatever network it is on, Meshploy's or not.
package meshstate

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/meshploy/apps/desktop/internal/hostenv"
)

// Network is one Tailscale daemon's connection.
type Network struct {
	// Connected is a daemon logged in and running.
	Connected bool
	// ControlURL is the control server it is connected to: a space's
	// Headscale, or Tailscale's own.
	ControlURL string
	// Tailnet is the network's name, as Tailscale's control server gives it.
	Tailnet string
}

// Tailscale's own control server: a network of Tailscale's, not a space's.
const tailscaleControl = "controlplane.tailscale.com"

// IsTailscale is a network on Tailscale's own service.
func (n Network) IsTailscale() bool {
	return n.Connected && Host(n.ControlURL) == tailscaleControl
}

// State is what joining a space would change.
type State struct {
	// Mesh is the daemon a join uses: Meshploy's own on Linux, the system's
	// Tailscale elsewhere.
	Mesh Network
	// System is the machine's own Tailscale on Linux, which a join leaves
	// connected. Empty elsewhere: there it is Mesh.
	System Network
	// Separate is whether the join uses a daemon of its own (Linux).
	Separate bool
}

// Paths of the daemons' command-line clients.
const (
	linuxMeshClient = "/usr/local/lib/meshploy/tailscale"
	linuxMeshSocket = "/run/meshploy-tailscale/tailscaled.sock"
)

var systemClients = map[string][]string{
	"darwin":  {"tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"},
	"windows": {"tailscale", `C:\Program Files\Tailscale\tailscale.exe`},
	"linux":   {"tailscale"},
}

// Read is this computer's state on goos.
func Read(ctx context.Context, goos string) State {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var st State
	if goos == "linux" {
		st.Separate = true
		if _, err := os.Stat(linuxMeshClient); err == nil {
			st.Mesh = query(ctx, linuxMeshClient, "--socket="+linuxMeshSocket)
		}
		if c := find(systemClients[goos]); c != "" {
			st.System = query(ctx, c)
		}
		return st
	}
	if c := find(systemClients[goos]); c != "" {
		st.Mesh = query(ctx, c)
	}
	return st
}

func find(candidates []string) string {
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

// query asks one daemon, through its client, for its status and the control
// server it uses. A daemon that cannot be asked counts as not connected.
func query(ctx context.Context, client string, pre ...string) Network {
	status, err := run(ctx, client, append(pre, "status", "--json")...)
	if err != nil {
		return Network{}
	}
	prefs, _ := run(ctx, client, append(pre, "debug", "prefs")...)
	n, _ := Parse(status, prefs)
	return n
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hostenv.Prepare(cmd)
	return cmd.Output()
}

// Parse reads `tailscale status --json` and `tailscale debug prefs`.
func Parse(status, prefs []byte) (Network, error) {
	var s struct {
		BackendState   string
		CurrentTailnet *struct{ Name string }
	}
	if err := json.Unmarshal(status, &s); err != nil {
		return Network{}, err
	}
	n := Network{Connected: s.BackendState == "Running"}
	if s.CurrentTailnet != nil {
		n.Tailnet = s.CurrentTailnet.Name
	}
	var p struct {
		ControlURL string
		LoggedOut  bool
	}
	if len(prefs) > 0 {
		if err := json.Unmarshal(prefs, &p); err != nil {
			return n, errors.New("could not read the daemon's settings")
		}
		n.ControlURL = p.ControlURL
		if p.LoggedOut {
			n.Connected = false
		}
	}
	return n, nil
}

// Host is a URL's host, lower case, without its port.
func Host(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Same is whether two control server addresses name the same server.
func Same(a, b string) bool {
	ha, hb := Host(a), Host(b)
	return ha != "" && ha == hb
}
