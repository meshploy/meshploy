package middleware

import (
	"net/http"
	"strings"
)

// HoldChanges refuses changes to an organization's resources, and a machine
// joining or leaving, while held says the cluster is being upgraded. Reading goes on, and
// webhooks pass: what they start waits by itself.
func HoldChanges(held func() bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, inOrg := orgIDFromPath(r.URL.Path)
			reads := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
			if reads || !inOrg && !strings.HasPrefix(r.URL.Path, "/api/v1/nodes/self-") || !held() {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"title":"Service Unavailable","status":503,"detail":"k3s is being upgraded: apps keep running, and changes are possible again in a few minutes"}`))
		})
	}
}
