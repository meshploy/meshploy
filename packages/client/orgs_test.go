package client_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/meshploy/packages/client"
)

// Any action the API asks to confirm says how.
func TestAnyActionAskingToConfirmSaysHow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"title":"Reauthentication required","status":403,"detail":"confirm it's you first"}`))
	}))
	defer srv.Close()

	c := client.New(srv.URL, "t")
	calls := map[string]func() error{
		"delete a project":          func() error { return c.DeleteProject("org", "p") },
		"make someone admin":        func() error { return c.UpdateMemberRole("org", "u", "admin") },
		"restore a backup":          func() error { return c.RestoreBackup("org", "p", "s", "b", "k") },
		"restore the system backup": func() error { return c.RestoreSystemBackup("org", "k") },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, client.ErrReauthRequired) || !strings.Contains(err.Error(), "meshploy auth confirm") {
			t.Errorf("%s: got %v, want ErrReauthRequired naming meshploy auth confirm", name, err)
		}
	}
}
