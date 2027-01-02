package join

import (
	"errors"
	"strings"
	"testing"
)

// Each system runs the script the console gives for it, with the token.
func TestScript(t *testing.T) {
	cases := []struct{ os, ext, join string }{
		{"linux", ".sh", "/install.sh | sh -s -- --token=mprov-abc"},
		{"darwin", ".sh", "/join/macos.sh | bash -s -- --token=mprov-abc"},
		{"windows", ".ps1", "(Invoke-RestMethod https://api.acme.dev/join/windows.ps1))) -Token mprov-abc"},
	}
	for _, c := range cases {
		s, ext, err := Script(Plan{OS: c.os, APIURL: "https://api.acme.dev/", Token: "mprov-abc"})
		if err != nil || ext != c.ext {
			t.Fatalf("%s: %v %q", c.os, err, ext)
		}
		if !strings.Contains(s, c.join) {
			t.Errorf("%s join line missing:\n%s", c.os, s)
		}
		// Without an authority (an install with a public certificate)
		// nothing is trusted.
		for _, trust := range []string{"add-trusted-cert", "certutil", "ca-certificates", "ca-trust", "--cacert", "SSL_CERT_DIR"} {
			if strings.Contains(s, trust) {
				t.Errorf("%s trusts an authority it was not given (%s)", c.os, trust)
			}
		}
	}
}

// A local install's authority never joins the system's store for everything
// on Linux or macOS: the downloads are given it, Linux's mesh daemon reads it
// from a folder of its own, and macOS trusts it for TLS to the control
// server's name alone.
func TestScriptKeepsTheAuthorityNarrow(t *testing.T) {
	p := Plan{APIURL: "https://192.168.50.211", HeadscaleURL: "https://192.168.50.211:8443", Token: "mprov-abc", CAPEM: "pem"}

	p.OS = "linux"
	s, _, err := Script(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"update-ca-certificates", "update-ca-trust", "/usr/local/share/ca-certificates", "/etc/pki/ca-trust/source/anchors"} {
		if strings.Contains(s, banned) {
			t.Errorf("linux adds the authority to the system's store (%s):\n%s", banned, s)
		}
	}
	for _, want := range []string{LinuxCADir + "/local.crt", "meshploy-tailscaled.service.d/20-meshploy-ca.conf", "Environment=SSL_CERT_DIR=", `curl -fsSL --cacert "$ca" https://192.168.50.211/install.sh`} {
		if !strings.Contains(s, want) {
			t.Errorf("linux script lacks %q:\n%s", want, s)
		}
	}
	if i, j := strings.Index(s, "20-meshploy-ca.conf"), strings.Index(s, "/install.sh"); i < 0 || i > j {
		t.Errorf("the mesh daemon must be told of the authority before the join starts it:\n%s", s)
	}

	p.OS = "darwin"
	s, _, _ = Script(p)
	if !strings.Contains(s, "add-trusted-cert -d -r trustRoot -p ssl -s 192.168.50.211 ") {
		t.Errorf("macOS trust is not limited to TLS for the control server's name:\n%s", s)
	}
	if !strings.Contains(s, `curl -fsSL --cacert "$ca" https://192.168.50.211/join/macos.sh`) {
		t.Errorf("macOS download is not given the authority:\n%s", s)
	}
}

func TestScriptRefusesWhatItCannotCarry(t *testing.T) {
	for _, p := range []Plan{
		{OS: "linux", APIURL: "https://x", Token: ""},
		{OS: "linux", APIURL: "https://x", Token: "mprov-a; rm -rf /"},
		{OS: "linux", APIURL: "https://x$(id)", Token: "mprov-a"},
		{OS: "linux", APIURL: "https://x;id", Token: "mprov-a"},
		{OS: "linux", APIURL: "https://x|id", Token: "mprov-a"},
		{OS: "linux", APIURL: "file:///etc/passwd", Token: "mprov-a"},
		{OS: "plan9", APIURL: "https://x", Token: "mprov-a"},
	} {
		if _, _, err := Script(p); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
}

// A join that failed says why in the error, which is all the window shows.
func TestAFailedJoinSaysWhy(t *testing.T) {
	failed := errors.New("exit status 1")
	for out, want := range map[string]string{
		"  -> Downloading\n\x1b[0;31m  X  The gateway refused this token.\x1b[0m\n\n": "the join did not finish: The gateway refused this token.",
		"  X  The gateway refused this token.\r\n<html>\r\n501\r\n":                   "the join did not finish: The gateway refused this token.",
		"\x1b[0;31m  ✘\x1b[0m  No systemd here.\n":                                    "the join did not finish: No systemd here.",
		"first\nlast\n": "the join did not finish: last",
		"":              "the join did not finish: exit status 1",
	} {
		if err := explain(out, failed); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", out, err, want)
		}
	}
	if err := explain("  X  something it got past", nil); err != nil {
		t.Errorf("a join that worked gave %v", err)
	}
}
