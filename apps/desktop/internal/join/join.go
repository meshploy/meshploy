// Package join puts this machine on a space's mesh, as a mesh-only node: the
// same scripts the console's "Connect a node" gives for each system, run with
// the administrator rights they need, after the person asks.
//
// The single-use token is written into a script only its owner can read and
// passed to the elevated shell by path, so it never appears on a command line
// another user could list.
package join

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/meshploy/apps/desktop/internal/hostenv"
)

// Plan is what joining runs.
type Plan struct {
	// OS is "linux", "darwin" or "windows".
	OS     string
	APIURL string
	// HeadscaleURL is where the mesh's control server answers, for a local
	// install the one name its authority is trusted for on macOS.
	HeadscaleURL string
	// Token is a single-use provisioning token minted for a mesh-only node.
	Token string
	// CAPEM, for a local install, is its own authority. It is never added to
	// the system's store for everything: the join's downloads are given it
	// directly, and the mesh daemon is told of it on its own.
	CAPEM string
}

// LinuxCADir is where a local install's authority is kept on Linux, outside
// the system's store: only Meshploy's mesh daemon reads it.
const LinuxCADir = "/etc/meshploy/ca"

// safeURL is an http or https address made of characters a script carries
// as they are.
func safeURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, false
	}
	for _, r := range raw {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".-_:/[]", r)) {
			return nil, false
		}
	}
	return u, true
}

// Script is the script for the plan's system and the extension it is run
// with.
func Script(p Plan) (string, string, error) {
	api := strings.TrimRight(p.APIURL, "/")
	if api == "" || p.Token == "" {
		return "", "", errors.New("a join needs the install's address and a token")
	}
	apiURL, ok := safeURL(api)
	if !ok || strings.ContainsAny(p.Token, "'\"`$\\ \n;|&()<>") {
		return "", "", errors.New("the address or token holds characters a script cannot carry")
	}
	ca := p.CAPEM != ""
	var b strings.Builder
	switch p.OS {
	case "linux":
		b.WriteString("#!/bin/sh\nset -e\n")
		if ca {
			// The mesh daemon finds the authority through SSL_CERT_DIR, the
			// system's own folders kept beside it; the downloads through a
			// bundle of the system's authorities and this one, for this run.
			b.WriteString(`ca="$(dirname "$0")/meshploy-ca.crt"
install -d -m 755 ` + LinuxCADir + `
install -m 644 "$ca" ` + LinuxCADir + `/local.crt
dirs=` + LinuxCADir + `
for d in /etc/pki/tls/certs /etc/ssl/certs; do [ -d "$d" ] && dirs="$d:$dirs"; done
mkdir -p /etc/systemd/system/meshploy-tailscaled.service.d
printf '[Service]\nEnvironment=SSL_CERT_DIR=%s\n' "$dirs" > /etc/systemd/system/meshploy-tailscaled.service.d/20-meshploy-ca.conf
systemctl daemon-reload 2>/dev/null || true
bundle="$(dirname "$0")/ca-bundle.crt"
: > "$bundle"
for f in /etc/ssl/certs/ca-certificates.crt /etc/pki/tls/certs/ca-bundle.crt /etc/ssl/cert.pem; do
  if [ -f "$f" ]; then cat "$f" >> "$bundle"; break; fi
done
cat "$ca" >> "$bundle"
export CURL_CA_BUNDLE="$bundle" SSL_CERT_DIR="$dirs"
`)
			fmt.Fprintf(&b, "curl -fsSL --cacert \"$ca\" %s/install.sh | sh -s -- --token=%s\n", api, p.Token)
		} else {
			fmt.Fprintf(&b, "curl -fsSL %s/install.sh | sh -s -- --token=%s\n", api, p.Token)
		}
		return b.String(), ".sh", nil
	case "darwin":
		b.WriteString("#!/bin/bash\nset -e\n")
		if ca {
			// The mesh client checks TLS against the System keychain, so the
			// authority goes there, trusted for TLS to the control server's
			// own name alone. The downloads are given it directly.
			host := apiURL.Hostname()
			if hs, ok := safeURL(strings.TrimRight(p.HeadscaleURL, "/")); ok {
				host = hs.Hostname()
			}
			b.WriteString(`ca="$(dirname "$0")/meshploy-ca.crt"` + "\n")
			fmt.Fprintf(&b, "security add-trusted-cert -d -r trustRoot -p ssl -s %s -k /Library/Keychains/System.keychain \"$ca\"\n", host)
			b.WriteString(`bundle="$(dirname "$0")/ca-bundle.crt"
cat /etc/ssl/cert.pem "$ca" > "$bundle"
export CURL_CA_BUNDLE="$bundle"
`)
			fmt.Fprintf(&b, "curl -fsSL --cacert \"$ca\" %s/join/macos.sh | bash -s -- --token=%s\n", api, p.Token)
		} else {
			fmt.Fprintf(&b, "curl -fsSL %s/join/macos.sh | bash -s -- --token=%s\n", api, p.Token)
		}
		return b.String(), ".sh", nil
	case "windows":
		b.WriteString("$ErrorActionPreference = 'Stop'\n")
		if ca {
			// Windows offers no store a single program reads, nor a trust
			// limited to names, and the mesh client checks TLS against
			// Root: the authority goes there.
			b.WriteString(`certutil -addstore -f Root (Join-Path $PSScriptRoot 'meshploy-ca.crt') | Out-Null` + "\n")
		}
		// It runs in a hidden window of its own, whose output the app cannot
		// read: what it says is left in a file beside it. An uncaught error
		// ends it with exit code 1.
		fmt.Fprintf(&b, "& ([scriptblock]::Create((Invoke-RestMethod %s/join/windows.ps1))) -Token %s *>&1 |\n"+
			"  ForEach-Object { \"$_\" } | Out-File -Encoding utf8 (Join-Path $PSScriptRoot '%s')\n", api, p.Token, windowsLog)
		return b.String(), ".ps1", nil
	}
	return "", "", fmt.Errorf("joining from %s is not supported", p.OS)
}

// windowsLog is where the Windows script leaves its output.
const windowsLog = "join.log"

// windowsLaunch asks for administrator rights and runs the script named by
// MESHPLOY_JOIN_SCRIPT, ending with its exit code, or with declinedCode when
// the person says no. The path comes by the environment, so no character of a
// person's folder name means anything here; the quotes keep its spaces.
const windowsLaunch = `$ErrorActionPreference = 'Stop'
try {
  $p = Start-Process powershell -Verb RunAs -WindowStyle Hidden -Wait -PassThru -ArgumentList ('-NoProfile -ExecutionPolicy Bypass -File "' + $env:MESHPLOY_JOIN_SCRIPT + '"')
} catch { exit 223 }
exit $p.ExitCode`

const declinedCode = 223

// errDeclined is a join the person did not give administrator rights for.
var errDeclined = errors.New("joining needs administrator rights, which were not given")

// Run writes the plan's script to a private folder and runs it with
// administrator rights, asking the person for them the system's own way.
// The folder, token and all, is removed when it ends.
func Run(ctx context.Context, p Plan) (string, error) {
	if p.OS == "" {
		p.OS = runtime.GOOS
	}
	script, ext, err := Script(p)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "meshploy-join-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "join"+ext)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		return "", err
	}
	if p.CAPEM != "" {
		if err := os.WriteFile(filepath.Join(dir, "meshploy-ca.crt"), []byte(p.CAPEM), 0o644); err != nil {
			return "", err
		}
	}
	var cmd *exec.Cmd
	switch p.OS {
	case "linux":
		cmd = exec.CommandContext(ctx, "pkexec", "sh", path)
	case "darwin":
		cmd = exec.CommandContext(ctx, "osascript", "-e",
			fmt.Sprintf(`do shell script "/bin/bash %s" with administrator privileges`, path))
	case "windows":
		cmd = exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", windowsLaunch)
		cmd.Env = append(os.Environ(), "MESHPLOY_JOIN_SCRIPT="+path)
	}
	hostenv.Prepare(cmd)
	b, err := cmd.CombinedOutput()
	out := string(b)
	if p.OS == "windows" {
		if log, lerr := os.ReadFile(filepath.Join(dir, windowsLog)); lerr == nil {
			out = strings.TrimPrefix(string(log), "\ufeff")
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == declinedCode {
			return out, errDeclined
		}
	}
	return out, explain(out, err)
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// errorMarks are what the scripts put before an error.
var errorMarks = []string{"X  ", "✘"}

// explain puts what a failed join said went wrong in its error, which is what
// the window shows: an exit code alone tells the person nothing. That is the
// last line a script marked as an error, or the last line of all.
func explain(out string, err error) error {
	if err == nil {
		return nil
	}
	why := ""
	marked := false
	for _, line := range strings.Split(ansi.ReplaceAllString(out, ""), "\n") {
		line = strings.TrimSpace(line)
		was := line
		for _, mark := range errorMarks {
			line = strings.TrimSpace(strings.TrimPrefix(line, mark))
		}
		if isMarked := line != was; line != "" && (isMarked || !marked) {
			why, marked = line, isMarked
		}
	}
	if why == "" {
		return fmt.Errorf("the join did not finish: %w", err)
	}
	return fmt.Errorf("the join did not finish: %s", why)
}
