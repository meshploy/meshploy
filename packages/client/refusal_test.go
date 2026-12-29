package client_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/meshploy/packages/client"
)

// A refusal is an error, never a success told to whoever asked.
func TestARefusalIsNotASuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"detail":"an agent may not do that"}`, http.StatusForbidden)
	}))
	defer srv.Close()

	c := client.New(srv.URL, "t")
	grant := client.GrantPermissionBody{}
	for name, err := range map[string]error{
		"grant a permission":    c.GrantPermission("org", "u", grant),
		"revoke a permission":   c.RevokePermission("org", "u", grant),
		"delete an agent":       c.DeleteAgent("org", "a"),
		"delete a config file":  c.DeleteConfigFile("org", "p", "f"),
		"attach a config file":  c.AttachConfigFile("org", "p", "f", "s"),
		"detach a config file":  c.DetachConfigFile("org", "p", "f", "s"),
		"set the edge fallback": c.SetEdgeFallback("org", "u", nil),
	} {
		if err == nil {
			t.Errorf("%s: a refusal was told as a success", name)
		}
	}
}
