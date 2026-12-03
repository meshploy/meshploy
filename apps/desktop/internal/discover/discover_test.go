package discover

import "testing"

// The records the installer writes (deploy/install.sh, meshploy.service).
func TestFromTXT(t *testing.T) {
	f, ok := FromTXT(`Meshploy\ on\ meshbox`, "meshbox.local.", []string{
		"v=1",
		"console=https://192.168.50.211",
		"api=https://192.168.50.211/",
		"headscale=https://192.168.50.211:8443",
		"ca=sha256:5aaf1a0c",
		"junk",
	})
	if !ok {
		t.Fatal("dropped")
	}
	want := Found{Name: "Meshploy on meshbox", Host: "meshbox.local", ConsoleURL: "https://192.168.50.211",
		APIURL: "https://192.168.50.211", HeadscaleURL: "https://192.168.50.211:8443", CAFingerprint: "sha256:5aaf1a0c"}
	if f != want {
		t.Errorf("got %+v", f)
	}

	// The API defaults to the console's address; no console is no install.
	if f, _ := FromTXT("x", "x.local.", []string{"console=https://10.0.0.2"}); f.APIURL != "https://10.0.0.2" {
		t.Errorf("api default: %+v", f)
	}
	if _, ok := FromTXT("x", "x.local.", []string{"v=1"}); ok {
		t.Error("an announcement with no console was kept")
	}
}
