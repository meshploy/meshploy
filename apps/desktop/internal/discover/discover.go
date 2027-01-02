// Package discover finds local Meshploy installs on this network: each
// announces itself over mDNS as _meshploy._tcp, with its addresses and its
// certificate authority's fingerprint in the announcement.
package discover

import (
	"context"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/grandcat/zeroconf"
)

// Service is the mDNS service type a local install announces.
const Service = "_meshploy._tcp"

// Found is one install heard on the network.
type Found struct {
	// Name is what it calls itself, such as "Meshploy on meshbox".
	Name string `json:"name"`
	// Host is its .local name.
	Host         string `json:"host"`
	ConsoleURL   string `json:"console_url"`
	APIURL       string `json:"api_url"`
	HeadscaleURL string `json:"headscale_url,omitempty"`
	// CAFingerprint is its authority's SHA-256, as "sha256:<hex>".
	CAFingerprint string `json:"ca_fingerprint,omitempty"`
}

// FromTXT reads an announcement's records. An announcement with no console
// address is not one the app can use, and is dropped (ok false).
func FromTXT(instance, host string, txt []string) (Found, bool) {
	f := Found{Name: unescape(instance), Host: strings.TrimSuffix(host, ".")}
	for _, kv := range txt {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "console":
			f.ConsoleURL = strings.TrimRight(v, "/")
		case "api":
			f.APIURL = strings.TrimRight(v, "/")
		case "headscale":
			f.HeadscaleURL = strings.TrimRight(v, "/")
		case "ca":
			f.CAFingerprint = v
		}
	}
	if f.ConsoleURL == "" {
		return Found{}, false
	}
	if f.APIURL == "" {
		f.APIURL = f.ConsoleURL
	}
	return f, true
}

// unescape undoes DNS-SD's escaping of an instance name ("Meshploy\ on\ x").
func unescape(s string) string {
	return strings.ReplaceAll(s, `\ `, " ")
}

// Browse listens for wait and returns every install heard, each once, by
// name.
func Browse(ctx context.Context, wait time.Duration) ([]Found, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	browse := listen
	if runtime.GOOS == "windows" {
		browse = ask
	}
	heard, err := browse(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]Found{}
	for _, f := range heard {
		seen[f.APIURL] = f
	}
	out := make([]Found, 0, len(seen))
	for _, f := range seen {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// listen hears announcements on mDNS's own port, until ctx ends.
func listen(ctx context.Context) ([]Found, error) {
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return nil, err
	}
	entries := make(chan *zeroconf.ServiceEntry)
	var out []Found
	done := make(chan struct{})
	go func() {
		defer close(done)
		for e := range entries {
			if f, ok := FromTXT(e.Instance, e.HostName, e.Text); ok {
				out = append(out, f)
			}
		}
	}()
	if err := resolver.Browse(ctx, Service, "local.", entries); err != nil {
		return nil, err
	}
	<-ctx.Done()
	<-done
	return out, nil
}
