package middleware

import (
	"encoding/json"
	"net/http"
	"strings"
)

// HoldChanges refuses changes to an organization's resources, and a machine
// joining or leaving, while why says the cluster cannot take any. Reading goes on, and
// webhooks pass: what they start waits by itself.
func HoldChanges(why func() string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, inOrg := orgIDFromPath(r.URL.Path)
			reads := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
			if reads || !inOrg && !strings.HasPrefix(r.URL.Path, "/api/v1/nodes/self-") {
				next.ServeHTTP(w, r)
				return
			}
			detail := why()
			if detail == "" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"title": "Service Unavailable", "status": http.StatusServiceUnavailable, "detail": detail})
		})
	}
}
