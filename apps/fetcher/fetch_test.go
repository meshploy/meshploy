package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func init() { backoff = func(int) time.Duration { return time.Millisecond } }

type testFetch struct {
	*fetcher
	said []string
}

func newFetch(t *testing.T, srv *httptest.Server, files ...File) *testFetch {
	t.Helper()
	tf := &testFetch{}
	client := newClient(func(netip.Addr) bool { return true })
	client.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig
	tf.fetcher = &fetcher{
		spec:   Spec{Dir: t.TempDir(), MaxBytes: 1 << 20, Files: files},
		client: client,
		space:  func(string) (int64, int64, error) { return 900, 1000, nil },
		say:    func(k, s string) { tf.said = append(tf.said, k+" "+s) },
	}
	return tf
}

func read(t *testing.T, f *testFetch, path string) string {
	t.Helper()
	b, err := os.ReadFile(f.at(path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOnlyPublicAddresses(t *testing.T) {
	for addr, want := range map[string]bool{
		"1.1.1.1": true, "2606:4700::1111": true, "64:ff9b::101:101": true,
		"127.0.0.1": false, "10.42.0.7": false, "10.43.0.1": false, "192.168.1.1": false, "172.17.0.1": false,
		"169.254.169.254": false, "100.64.0.1": false, "100.100.100.200": false, "0.0.0.0": false, "255.255.255.255": false,
		"224.0.0.1": false, "::1": false, "::": false, "fe80::1": false, "fd7a:115c:a1e0::1": false, "::ffff:127.0.0.1": false,
		"64:ff9b::a9fe:a9fe": false, "2002:7f00:1::": false, "2002:a00:1::": false, "ff02::1": false,
	} {
		if got := allowed(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}

// The name says nothing: the connection's own address does.
func TestAPrivateAddressIsRefusedAsItConnects(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	f := newFetch(t, srv, File{Path: "a", URL: strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)})
	f.client = newClient(allowed)
	_, err := f.fetch(t.Context())
	if err == nil || !strings.Contains(err.Error(), "not a public address") || hit {
		t.Fatalf("err %v, reached %v", err, hit)
	}
	if len(f.said) != 0 {
		t.Errorf("a refusal is not tried again: %v", f.said)
	}
}

func TestDownloadsChecksAndKeeps(t *testing.T) {
	hits := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprint(w, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	defer srv.Close()
	files := []File{{Path: "sub/a.onnx", URL: srv.URL + "/aaaa", Size: 4, SHA256: sum("aaaa")}, {Path: "b.json", URL: srv.URL + "/bbb"}}
	f := newFetch(t, srv, files...)
	got, err := f.fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if read(t, f, "sub/a.onnx") != "aaaa" || got[1].SHA256 != sum("bbb") || got[1].Size != 3 {
		t.Fatalf("%+v", got)
	}
	if st, _ := os.Stat(f.at("b.json")); st.Mode().Perm() != 0o444 {
		t.Errorf("mode %v", st.Mode())
	}
	again := &testFetch{fetcher: &fetcher{spec: f.spec, client: f.client, space: f.space, say: f.say}}
	if _, err := again.fetch(t.Context()); err != nil || hits != 2 {
		t.Fatalf("err %v, %d requests: a finished download is not repeated", err, hits)
	}
	// Rechecking finds a file that changed, and brings the right one back.
	if err := os.Chmod(f.at("sub/a.onnx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.at("sub/a.onnx"), []byte("evil"), 0o644); err != nil {
		t.Fatal(err)
	}
	again.spec.Recheck = true
	if _, err := again.fetch(t.Context()); err != nil || read(t, f, "sub/a.onnx") != "aaaa" {
		t.Fatalf("err %v, content %q", err, read(t, f, "sub/a.onnx"))
	}
}

func TestAWrongChecksumLeavesNothing(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "evil") }))
	defer srv.Close()
	f := newFetch(t, srv, File{Path: "a", URL: srv.URL, Size: 4, SHA256: sum("good")})
	if _, err := f.fetch(t.Context()); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(f.spec.Dir, "*"))
	if len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestACutConnectionGoesOn(t *testing.T) {
	const whole = "0123456789"
	var ranges []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges = append(ranges, r.Header.Get("Range"))
		if r.Header.Get("Range") == "" {
			w.Header().Set("Content-Length", "10")
			fmt.Fprint(w, whole[:4])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(whole))
	}))
	defer srv.Close()
	f := newFetch(t, srv, File{Path: "a", URL: srv.URL, Size: 10, SHA256: sum(whole)})
	if _, err := f.fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if read(t, f, "a") != whole || len(ranges) != 2 || ranges[1] != "bytes=4-" {
		t.Errorf("%q after %v", read(t, f, "a"), ranges)
	}
	// With no checksum to prove the halves belong together it starts over.
	ranges = nil
	f = newFetch(t, srv, File{Path: "a", URL: srv.URL, Size: 10})
	if _, err := f.fetch(t.Context()); err == nil || strings.Join(ranges, "") != "" {
		t.Errorf("err %v, ranges %q", err, ranges)
	}
}

func TestSizeIsAPromise(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/quiet" {
			w.(http.Flusher).Flush() // no Content-Length
		}
		fmt.Fprint(w, strings.Repeat("x", 100))
	}))
	defer srv.Close()
	for _, path := range []string{"/said", "/quiet"} {
		f := newFetch(t, srv, File{Path: "a", URL: srv.URL + path, Size: 10})
		if _, err := f.fetch(t.Context()); err == nil || !strings.Contains(err.Error(), "larger") {
			t.Errorf("%s: %v", path, err)
		}
		f = newFetch(t, srv, File{Path: "a", URL: srv.URL + path}, File{Path: "b", URL: srv.URL + path})
		f.spec.MaxBytes = 150
		if _, err := f.fetch(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "b: ") {
			t.Errorf("%s: together they pass the limit: %v", path, err)
		}
	}
}

func TestDiskIsKeptFree(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, strings.Repeat("x", 100)) }))
	defer srv.Close()
	for _, c := range []struct {
		free, size    int64
		refused, warn bool
	}{{900, 100, false, false}, {250, 100, false, true}, {190, 100, true, false}, {190, 0, true, true}} {
		f := newFetch(t, srv, File{Path: "a", URL: srv.URL, Size: c.size})
		f.space = func(string) (int64, int64, error) { return c.free, 1000, nil }
		_, err := f.fetch(t.Context())
		if (err != nil) != c.refused || strings.Contains(strings.Join(f.said, "\n"), "80%") != c.warn {
			t.Errorf("%+v: err %v, said %v", c, err, f.said)
		}
	}
}

func TestTheTokenStaysWithItsHost(t *testing.T) {
	var elsewhere, here string
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere = r.Header.Get("Authorization")
		fmt.Fprint(w, "ok")
	}))
	defer other.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/plain" {
			http.Redirect(w, r, "http://example.com/x", http.StatusFound)
			return
		}
		if r.URL.Path == "/loop" {
			http.Redirect(w, r, "/loop", http.StatusFound)
			return
		}
		here = r.Header.Get("Authorization")
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	f := newFetch(t, srv, File{Path: "a", URL: srv.URL + "/f"})
	f.token = "hf_secret"
	if _, err := f.fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if here != "Bearer hf_secret" || elsewhere != "" {
		t.Errorf("here %q, elsewhere %q", here, elsewhere)
	}
	for path, why := range map[string]string{"/plain": "not https", "/loop": "too many times"} {
		f := newFetch(t, srv, File{Path: "a", URL: srv.URL + path})
		if _, err := f.fetch(t.Context()); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestPathsStayInside(t *testing.T) {
	for p, want := range map[string]bool{
		"a.onnx": true, "sub/a.onnx": true, "": false, ".": false, "../a": false, "/etc/passwd": false, "a/../../b": false,
		"a//b": false, "./a": false, manifestName: false, "a.partial": false, `a\b`: false,
	} {
		if safePath(p) != want {
			t.Errorf("%q: %v", p, !want)
		}
	}
	f := &fetcher{spec: Spec{Dir: t.TempDir(), Files: []File{{Path: "a", URL: "http://example.com/a"}}}}
	if _, err := f.fetch(t.Context()); err == nil || !strings.Contains(err.Error(), "https") {
		t.Error(err)
	}
}

func TestAnswersThatWillNotChange(t *testing.T) {
	code, hits := 0, 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits++; w.WriteHeader(code) }))
	defer srv.Close()
	for c, tries := range map[int]int{401: 1, 403: 1, 404: 1, 410: 1, 429: attempts, 503: attempts} {
		code, hits = c, 0
		f := newFetch(t, srv, File{Path: "a", URL: srv.URL})
		if _, err := f.fetch(t.Context()); err == nil || hits != tries {
			t.Errorf("%d: asked %d times, want %d (%v)", c, hits, tries, err)
		}
	}
}

func TestAStalledDownloadIsStartedAgain(t *testing.T) {
	stall = 50 * time.Millisecond
	defer func() { stall = time.Minute }()
	n := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n++; n == 1 {
			w.Header().Set("Content-Length", "2")
			fmt.Fprint(w, "o")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, "ok")
	}))
	defer srv.Close()
	f := newFetch(t, srv, File{Path: "a", URL: srv.URL})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := f.fetch(ctx); err != nil || read(t, f, "a") != "ok" {
		t.Fatal(err)
	}
}

// The disk had room when the download began, and something filled it since.
func TestADiskThatFillsUpStopsTheDownload(t *testing.T) {
	old := roomEvery
	roomEvery = 10
	defer func() { roomEvery = old }()
	body := strings.Repeat("x", 100_000)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
	defer srv.Close()
	f := newFetch(t, srv, File{Path: "a", URL: srv.URL, Size: int64(len(body)), SHA256: sum(body)})
	looks := 0
	f.space = func(string) (int64, int64, error) {
		if looks++; looks > 1 {
			return 1 << 20, 1 << 30, nil
		}
		return 1 << 30, 1 << 30, nil
	}
	_, err := f.fetch(t.Context())
	if err == nil || !strings.Contains(err.Error(), "filled up meanwhile") {
		t.Fatalf("got %v after %d looks, %v", err, looks, f.said)
	}
	if left, _ := os.ReadDir(f.spec.Dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
