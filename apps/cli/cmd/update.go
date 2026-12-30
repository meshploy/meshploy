package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const githubRepo = "meshploy/meshploy"

// githubWeb is where releases are read from, and githubAPI where they are with
// a token: without one, it takes 60 requests an hour per address. It is also
// asked when the site did not answer, but not for a release's deploy/ archive,
// which only the site gives without a token. Vars so tests can serve releases from a local
// server.
var (
	githubWeb = "https://github.com"
	githubAPI = "https://api.github.com"
)

// checksumAsset is what the release workflow publishes beside the binaries.
const checksumAsset = "SHA256SUMS"

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Download and replace the CLI binary with the latest stable release",
	RunE: func(cmd *cobra.Command, args []string) error {
		pat, _ := cmd.Flags().GetString("token")
		if pat == "" {
			pat = os.Getenv("GITHUB_PAT")
		}
		edge, _ := cmd.Flags().GetBool("edge")

		exePath, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve binary path: %w", err)
		}
		return updateCLI(cmd.OutOrStdout(), pat, edge, exePath, cliAssets(runtime.GOARCH)...)
	},
}

// cliAssets names the CLI's release asset for goarch, in the order to look
// for it: meshploy-cli-linux-<arch>, then meshploy-linux-<arch>, its name
// before 0.30, which a release that predates the new one carries alone.
func cliAssets(goarch string) []string {
	return []string{"meshploy-cli-linux-" + goarch, "meshploy-linux-" + goarch}
}

// updateCLI replaces the binary at exePath with the first of assetNames the
// newest release on the channel carries, checked against the release's
// SHA256SUMS first.
func updateCLI(w io.Writer, pat string, edge bool, exePath string, assetNames ...string) error {
	var channel string
	if edge {
		channel = "cli-latest"
		fmt.Fprintln(w, "Fetching edge release…")
	} else {
		channel = "latest"
		fmt.Fprintln(w, "Fetching latest stable release…")
	}

	assets, err := releaseAssets(pat, channel)
	if err != nil {
		return err
	}
	var assetName, assetURL string
	for _, name := range assetNames {
		if url := assets[name]; url != "" {
			assetName, assetURL = name, url
			break
		}
	}
	if assetURL == "" {
		return fmt.Errorf("no asset %q found in release %s", assetNames[0], channel)
	}

	// The checksums come from the same release as the binary, so they catch a
	// corrupted or truncated download, not a compromised release. A release
	// published before they existed has none; refusing it would strand every
	// install on that release, so it is installed with a warning.
	want := ""
	if sumsURL := assets[checksumAsset]; sumsURL != "" {
		if want, err = expectedChecksum(pat, sumsURL, assetName); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(w, "warning: this release publishes no %s, so the download cannot be verified\n", checksumAsset)
	}

	fmt.Fprintf(w, "Downloading %s…\n", assetName)
	if err := downloadReplace(pat, assetURL, exePath, want); err != nil {
		return err
	}
	if want != "" {
		fmt.Fprintf(w, "✔  Verified against the release's %s\n", checksumAsset)
	}
	fmt.Fprintf(w, "✔  meshploy updated at %s\n", exePath)

	// Meshploy's mesh is published with the CLI and follows it: a machine
	// that runs it would otherwise keep the Tailscale it was installed with.
	if !meshRunsHere() {
		return nil
	}
	if !meshAsRoot() {
		fmt.Fprintln(w, "Meshploy's mesh runs here: sudo meshploy update brings it to this release too")
		return nil
	}
	if err := refreshMesh(w, pat, channel, assets); err != nil {
		return fmt.Errorf("meshploy was updated, but Meshploy's mesh was not: %w (sudo meshploy mesh install tries again)", err)
	}
	return nil
}

// releaseAssets returns the URL of every asset in the release, keyed by name:
// on the site, those its SHA256SUMS lists. With a token, or for a release
// without that file, they are the API's: for a private repo the site's URL
// redirects through storage that drops the Authorization header.
func releaseAssets(pat, channel string) (map[string]string, error) {
	if pat == "" {
		base := fmt.Sprintf("%s/%s/releases/download/%s/", githubWeb, githubRepo, channel)
		if channel == "latest" {
			base = fmt.Sprintf("%s/%s/releases/latest/download/", githubWeb, githubRepo)
		}
		if sums, err := checksums(pat, base+checksumAsset); err == nil {
			assets := map[string]string{checksumAsset: base + checksumAsset}
			for name := range sums {
				assets[name] = base + name
			}
			return assets, nil
		}
	}
	var url string
	if channel == "latest" {
		url = fmt.Sprintf("%s/repos/%s/releases/latest", githubAPI, githubRepo)
	} else {
		url = fmt.Sprintf("%s/repos/%s/releases/tags/%s", githubAPI, githubRepo, channel)
	}
	req, _ := http.NewRequest("GET", url, nil)
	if pat != "" {
		req.Header.Set("Authorization", "token "+pat)
	}
	req.Header.Set("Accept", "application/vnd.github+json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("GitHub API %d: %s", resp.StatusCode, string(b))
	}

	var release struct {
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, fmt.Errorf("parse release: %w", err)
	}
	assets := make(map[string]string, len(release.Assets))
	for _, a := range release.Assets {
		assets[a.Name] = a.URL
	}
	return assets, nil
}

// expectedChecksum returns the hash the release's SHA256SUMS lists for name.
func expectedChecksum(pat, sumsURL, name string) (string, error) {
	sums, err := checksums(pat, sumsURL)
	if err != nil {
		return "", err
	}
	if sums[name] == "" {
		return "", fmt.Errorf("%s lists no checksum for %s", checksumAsset, name)
	}
	return sums[name], nil
}

// checksums reads a release's SHA256SUMS: each asset's hash, by name.
func checksums(pat, sumsURL string) (map[string]string, error) {
	resp, err := getAsset(pat, sumsURL, 30*time.Second)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", checksumAsset, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", checksumAsset, err)
	}
	sums := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		// sha256sum writes "<hash>  <name>", or "<hash> *<name>" in binary mode.
		if f := strings.Fields(line); len(f) == 2 {
			sums[strings.TrimPrefix(f[1], "*")] = strings.ToLower(f[0])
		}
	}
	return sums, nil
}

// getAsset starts the download of one release asset.
func getAsset(pat, url string, timeout time.Duration) (*http.Response, error) {
	req, _ := http.NewRequest("GET", url, nil)
	if pat != "" {
		req.Header.Set("Authorization", "token "+pat)
	}
	// GitHub requires Accept: application/octet-stream to get the raw file.
	req.Header.Set("Accept", "application/octet-stream")

	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
	}
	return resp, nil
}

// downloadReplace downloads the binary to a temp file in the same directory,
// checks it against wantSHA when one is given, then atomically renames it over
// the current binary. A download that does not match never reaches dest.
func downloadReplace(pat, assetURL, dest, wantSHA string) error {
	resp, err := getAsset(pat, assetURL, 2*time.Minute)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()

	// Write to a temp file in the same directory as the binary so rename is
	// atomic (cross-device rename fails when /tmp is a separate filesystem).
	tmp, err := os.CreateTemp(filepath.Dir(dest), "meshploy-update-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // cleaned up if rename succeeds this is a no-op

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	tmp.Close()

	if got := hex.EncodeToString(h.Sum(nil)); wantSHA != "" && got != wantSHA {
		return fmt.Errorf("the download does not match its published checksum (got %s, want %s); %s was not replaced",
			got, wantSHA, dest)
	}

	if err := os.Chmod(tmpPath, 0755); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}

	if err := os.Rename(tmpPath, dest); err != nil {
		return fmt.Errorf("replace binary (may need sudo): %w", err)
	}
	return nil
}

func init() {
	updateCmd.Flags().String("token", "", "GitHub personal access token (or set GITHUB_PAT env var)")
	updateCmd.Flags().Bool("edge", false, "Install the edge build from main instead of the latest stable release")
	rootCmd.AddCommand(updateCmd)
}
