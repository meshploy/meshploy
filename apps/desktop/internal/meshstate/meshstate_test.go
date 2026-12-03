package meshstate

import "testing"

// Read from this computer's own Tailscale, on a personal network.
const (
	statusRunning  = `{"Version":"1.90.0","BackendState":"Running","CurrentTailnet":{"Name":"someone.github","MagicDNSSuffix":"tail448a8.ts.net"},"Self":{"HostName":"laptop"}}`
	prefsTailscale = `{"ControlURL":"https://controlplane.tailscale.com","LoggedOut":false,"WantRunning":true}`
)

func TestParse(t *testing.T) {
	n, err := Parse([]byte(statusRunning), []byte(prefsTailscale))
	if err != nil || !n.Connected || n.Tailnet != "someone.github" || !n.IsTailscale() {
		t.Fatalf("%+v %v", n, err)
	}

	// A space's Headscale is not Tailscale's network.
	n, _ = Parse([]byte(`{"BackendState":"Running","CurrentTailnet":{"Name":"meshbox"}}`),
		[]byte(`{"ControlURL":"https://192.168.50.211:8443"}`))
	if !n.Connected || n.IsTailscale() || !Same(n.ControlURL, "https://192.168.50.211:8443/") {
		t.Fatalf("%+v", n)
	}

	// Stopped, or logged out: on no network.
	for _, c := range [][2]string{
		{`{"BackendState":"Stopped"}`, prefsTailscale},
		{statusRunning, `{"ControlURL":"https://controlplane.tailscale.com","LoggedOut":true}`},
		{`{"BackendState":"NeedsLogin"}`, ``},
	} {
		if n, _ := Parse([]byte(c[0]), []byte(c[1])); n.Connected {
			t.Errorf("connected: %q", c[0])
		}
	}
}

func TestSame(t *testing.T) {
	if !Same("https://headscale.acme.dev", "https://HEADSCALE.acme.dev:443/") {
		t.Error("the same server")
	}
	if Same("https://headscale.acme.dev", "https://headscale.other.dev") || Same("", "") {
		t.Error("different servers, or none")
	}
}
