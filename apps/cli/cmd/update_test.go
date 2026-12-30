package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testAsset = "meshploy-linux-amd64"

// serveRelease stands in for GitHub: a latest release carrying the binary and,
// when sums is not empty, a SHA256SUMS asset.
func serveRelease(t *testing.T, binary []byte, sums string) {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+githubRepo+"/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		assets := []map[string]string{{"name": testAsset, "url": srv.URL + "/assets/bin"}}
		if sums != "" {
			assets = append(assets, map[string]string{"name": checksumAsset, "url": srv.URL + "/assets/sums"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"assets": assets})
	})
	asset := func(body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			// Without this header GitHub answers with JSON metadata, not the file.
			if r.Header.Get("Accept") != "application/octet-stream" {
				http.Error(w, "want octet-stream", http.StatusUnsupportedMediaType)
				return
			}
			_, _ = w.Write(body)
		}
	}
	mux.HandleFunc("/assets/bin", asset(binary))
	mux.HandleFunc("/assets/sums", asset([]byte(sums)))
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	useGitHub(t, srv.URL)
}

// useGitHub points the CLI at a stand-in for GitHub's API and site.
func useGitHub(t *testing.T, url string) {
	t.Helper()
	origAPI, origWeb := githubAPI, githubWeb
	githubAPI, githubWeb = url, url
	t.Cleanup(func() { githubAPI, githubWeb = origAPI, origWeb })
}

// GitHub's API answers 60 anonymous requests an hour per address, which an
// office or a school shares: nothing here may need it.
func TestAReleaseIsReadWithoutTheAPI(t *testing.T) {
	bin := []byte("new binary")
	site := "/" + githubRepo + "/releases/"
	files := map[string]string{
		site + "latest/download/" + checksumAsset:     sha256hex(bin) + "  " + testAsset + "\n",
		site + "latest/download/" + testAsset:         string(bin),
		site + "download/cli-latest/" + checksumAsset: sha256hex(bin) + "  " + testAsset + "\n",
		site + "download/cli-latest/" + testAsset:     string(bin),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == site+"latest" {
			http.Redirect(w, r, site+"tag/v1.2.3", http.StatusFound)
		} else if body, ok := files[r.URL.Path]; ok {
			_, _ = w.Write([]byte(body))
		} else {
			http.Error(w, "API rate limit exceeded", http.StatusForbidden)
		}
	}))
	t.Cleanup(srv.Close)
	useGitHub(t, srv.URL)

	for _, edge := range []bool{false, true} {
		exe := installedCLI(t)
		if err := updateCLI(&bytes.Buffer{}, "", edge, exe, testAsset); err != nil {
			t.Fatalf("edge %v: %v", edge, err)
		}
		assertCLI(t, exe, "new binary")
	}
	if ref, err := resolveUpgradeRef("", false); err != nil || ref != "v1.2.3" {
		t.Errorf("latest release = %q (%v), want v1.2.3", ref, err)
	}
}

func sha256hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// installedCLI is a binary where os.Executable would point, in a directory
// that must hold nothing else afterwards.
func installedCLI(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "meshploy")
	if err := os.WriteFile(path, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertCLI(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("binary = %q (%v), want %q", got, err, want)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("temp files left beside the binary: %v", entries)
	}
}

func TestUpdateCLIVerifiesTheDownload(t *testing.T) {
	bin := []byte("new binary")
	// Both formats sha256sum writes: text mode for one entry, binary for ours.
	serveRelease(t, bin, "0000  meshploy-linux-arm64\n"+sha256hex(bin)+" *"+testAsset+"\n")
	exe := installedCLI(t)

	var out bytes.Buffer
	if err := updateCLI(&out, "", false, exe, testAsset); err != nil {
		t.Fatal(err)
	}
	assertCLI(t, exe, "new binary")
	if fi, _ := os.Stat(exe); fi.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	if !strings.Contains(out.String(), "Verified") {
		t.Errorf("output: %s", out.String())
	}
}

func TestUpdateCLIRefusesADownloadThatDoesNotMatch(t *testing.T) {
	serveRelease(t, []byte("tampered or truncated"), sha256hex([]byte("new binary"))+"  "+testAsset+"\n")
	exe := installedCLI(t)

	err := updateCLI(&bytes.Buffer{}, "", false, exe, testAsset)
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("got %v", err)
	}
	assertCLI(t, exe, "old binary")
}

func TestUpdateCLIRefusesWhenTheChecksumsDoNotListIt(t *testing.T) {
	serveRelease(t, []byte("new binary"), "0000  meshploy-linux-arm64\n")
	exe := installedCLI(t)

	err := updateCLI(&bytes.Buffer{}, "", false, exe, testAsset)
	if err == nil || !strings.Contains(err.Error(), "lists no checksum") {
		t.Fatalf("got %v", err)
	}
	assertCLI(t, exe, "old binary")
}

// Releases published before checksums existed have none. Refusing them would
// strand every install on such a release, so the update goes ahead, said.
func TestUpdateCLIWarnsWhenTheReleaseHasNoChecksums(t *testing.T) {
	serveRelease(t, []byte("new binary"), "")
	exe := installedCLI(t)

	var out bytes.Buffer
	if err := updateCLI(&out, "", false, exe, testAsset); err != nil {
		t.Fatal(err)
	}
	assertCLI(t, exe, "new binary")
	if !strings.Contains(out.String(), "cannot be verified") {
		t.Errorf("no warning in: %s", out.String())
	}
}

// A release before 0.30 carries the CLI only as meshploy-linux-<arch>.
func TestUpdateCLIFallsBackToTheNameBefore030(t *testing.T) {
	if got := cliAssets("amd64"); len(got) != 2 || got[0] != "meshploy-cli-linux-amd64" || got[1] != testAsset {
		t.Fatalf("cliAssets = %v", got)
	}
	bin := []byte("new binary")
	serveRelease(t, bin, sha256hex(bin)+"  "+testAsset+"\n")
	exe := installedCLI(t)

	var out bytes.Buffer
	if err := updateCLI(&out, "", false, exe, cliAssets("amd64")...); err != nil {
		t.Fatal(err)
	}
	assertCLI(t, exe, "new binary")
	if !strings.Contains(out.String(), "Downloading "+testAsset) {
		t.Errorf("output: %s", out.String())
	}
}
