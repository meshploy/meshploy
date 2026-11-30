package proxy

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/meshploy/packages/proxy/cache"
)

// identityApp serves app.example.com and records the headers each request
// reached it with.
func identityApp(t *testing.T) (*Handler, *http.Header) {
	t.Helper()
	got := new(http.Header)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = r.Header.Clone()
	}))
	t.Cleanup(app.Close)
	u, _ := url.Parse(app.URL)
	port, _ := strconv.Atoi(u.Port())
	c := cache.New(nil, 0)
	c.Set("app.example.com", []cache.TargetEntry{{Path: "/", TargetIP: u.Hostname(), TargetPort: port}})
	return NewHandler(c), got
}

func forgedRequest() *http.Request {
	r := httptest.NewRequest("GET", "http://app.example.com/api/me", nil)
	r.Header.Set("X-Meshploy-User-Email", "someone@example.invalid")
	r.Header.Set("X-Meshploy-User-Role", "owner")
	r.Header.Set("x-meshploy-user-teams", "admins")
	r.Header.Set("X-Meshploy-User-Anything-Later", "1")
	r.Header.Set("X-Meshploy-Email", "someone@example.invalid")
	r.Header.Set("X-Meshploy-Unrelated", "kept")
	return r
}

// Behind no gate, a visitor's claim about who they are never reaches the app.
func TestForgedIdentityIsDroppedWithoutAGate(t *testing.T) {
	withGates(t)
	h, got := identityApp(t)
	h.ServeHTTP(httptest.NewRecorder(), forgedRequest())
	for k := range *got {
		if k == "X-Meshploy-Email" || len(k) >= len(visitorHeaderPrefix) && k[:len(visitorHeaderPrefix)] == visitorHeaderPrefix {
			t.Errorf("%s reached the app", k)
		}
	}
	if got.Get("X-Meshploy-Unrelated") != "kept" {
		t.Error("a header that names no one was dropped too")
	}
}

// A gate that lets a visitor through sets who they are after the forged copy
// is gone, and the app gets the gate's alone.
func TestAGatesIdentityReachesTheApp(t *testing.T) {
	withGates(t, func(w http.ResponseWriter, r *http.Request, _ Target) bool {
		if r.Header.Get("X-Meshploy-User-Email") != "" {
			t.Error("the gate saw the visitor's own claim")
		}
		r.Header.Set("X-Meshploy-User-Email", "signed-in@example.com")
		r.Header.Set("X-Meshploy-User-Role", "viewer")
		return false
	})
	h, got := identityApp(t)
	h.ServeHTTP(httptest.NewRecorder(), forgedRequest())
	if got.Get("X-Meshploy-User-Email") != "signed-in@example.com" || got.Get("X-Meshploy-User-Role") != "viewer" {
		t.Errorf("app got email %q role %q", got.Get("X-Meshploy-User-Email"), got.Get("X-Meshploy-User-Role"))
	}
	if got.Get("X-Meshploy-User-Teams") != "" || got.Get("X-Meshploy-Email") != "" {
		t.Error("a forged header the gate did not set reached the app")
	}
}
