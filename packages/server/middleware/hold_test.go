package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHoldChanges(t *testing.T) {
	const org = "/api/v1/orgs/7b0c5c1e-8d55-4d0f-9d5e-0a4f4f7f3c11"
	for _, c := range []struct {
		method, path string
		held         bool
		want         int
	}{
		{"POST", org + "/projects", true, 503},
		{"DELETE", org + "/projects/x", true, 503},
		{"POST", "/api/v1/nodes/self-register", true, 503},
		{"DELETE", "/api/v1/nodes/self-deregister", true, 503},
		{"GET", org + "/projects", true, 200},
		{"POST", "/api/v1/auth/login", true, 200},
		{"POST", "/api/v1/webhooks/git/github/x", true, 200},
		{"POST", org + "/projects", false, 200},
	} {
		w := httptest.NewRecorder()
		HoldChanges(func() bool { return c.held })(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).
			ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		if w.Code != c.want {
			t.Errorf("%s %s, held %t: got %d want %d", c.method, c.path, c.held, w.Code, c.want)
		}
	}
}
