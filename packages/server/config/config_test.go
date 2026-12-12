package config

import (
	"strings"
	"testing"
)

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://localhost/meshploy")
	t.Setenv("JWT_SECRET", "secret")
	t.Setenv("ENCRYPTION_KEY", strings.Repeat("k", 32))
}

// A mistyped MESH_RELAY stops the API rather than leaving the mesh on relays
// nobody asked for.
func TestLoadRefusesAnUnknownRelayMode(t *testing.T) {
	setRequired(t)
	t.Setenv("MESH_RELAY", "ours")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MESH_RELAY") {
		t.Fatalf("want an error naming MESH_RELAY, got %v", err)
	}
}

func TestRelayInUse(t *testing.T) {
	cases := []struct {
		relay, dnsMode, want string
	}{
		{"", "delegation", RelayInUseTailscale},
		{"own", "ondemand", RelayInUseOwn},
		{"own-only", "delegation", RelayInUseOwnOnly},
		// A local install's relay is its own and the only one, whatever
		// MESH_RELAY says.
		{"", "local", RelayInUseOwnOnly},
		{"own", "local", RelayInUseOwnOnly},
	}
	for _, c := range cases {
		setRequired(t)
		t.Setenv("MESH_RELAY", c.relay)
		t.Setenv("DNS_MODE", c.dnsMode)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.RelayInUse(); got != c.want {
			t.Errorf("MESH_RELAY=%q DNS_MODE=%q: got %q, want %q", c.relay, c.dnsMode, got, c.want)
		}
	}
}
