// Package update asks whether a newer version of the app has been released.
// It installs nothing: a person is told, and downloads it the way they got
// this one.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Releases is where Meshploy's releases are listed.
const Releases = "https://api.github.com/repos/meshploy/meshploy/releases/latest"

// Page is the page of the newest release, with its downloads.
const Page = "https://github.com/meshploy/meshploy/releases/latest"

// Newer is the latest release's version when it is newer than current, or
// empty. A build that is not a release (no version, or one with a "+commit")
// is told of nothing but a version above its own.
func Newer(ctx context.Context, url, current string) (string, error) {
	have, ok := parse(current)
	if !ok {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "meshploy-desktop")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the list of releases answered %s", resp.Status)
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return "", err
	}
	latest, ok := parse(rel.TagName)
	if !ok {
		return "", fmt.Errorf("the latest release has no version: %q", rel.TagName)
	}
	for i := range latest {
		if latest[i] != have[i] {
			if latest[i] > have[i] {
				return strings.TrimPrefix(rel.TagName, "v"), nil
			}
			return "", nil
		}
	}
	return "", nil
}

// parse reads 0.33.0, v0.33.0 and 0.33.0+abc1234.
func parse(v string) ([3]int, bool) {
	var out [3]int
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "+")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
