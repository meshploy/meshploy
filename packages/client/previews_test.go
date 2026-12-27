package client_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/meshploy/packages/client"
)

// A preview's slug works wherever a level's does, for its logs and pods, and
// what changes a project's previews finds the project from any of its levels.
func TestAPreviewIsFoundByItsSlug(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/orgs/org/projects":
			fmt.Fprint(w, `[{"id":"p-shop","name":"Shop","slug":"shop","levels":[{"project_id":"p-staging","name":"staging","namespace":"shop-staging"}]}]`)
		case "/api/v1/orgs/org/projects/p-shop/environments":
			fmt.Fprint(w, `[{"project_id":"p-shop","name":"production","namespace":"shop"}]`)
		case "/api/v1/orgs/org/projects/p-shop/previews":
			fmt.Fprint(w, `[{"id":"v1","number":12,"status":"live","level_id":"p-pr","level_name":"pr-12"},{"id":"v2","number":13,"status":"idle"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := client.New(srv.URL, "t")

	if p, err := c.GetProjectOrLevel("org", "shop-pr-12"); err != nil || p.ID != "p-pr" || p.Name != "Shop (pr-12)" {
		t.Fatalf("got %+v, %v", p, err)
	}
	if p, err := c.GetProjectOrLevel("org", "shop-pr-13"); err == nil {
		t.Errorf("one that does not run has no project: %+v", p)
	}
	for _, ref := range []string{"shop", "p-shop", "shop-staging", "p-staging"} {
		if p, err := c.GetProjectOf("org", ref); err != nil || p.ID != "p-shop" {
			t.Errorf("%s: %+v, %v", ref, p, err)
		}
	}
	if _, err := c.GetProjectOf("org", "shop-pr-12"); err == nil {
		t.Error("a preview has no previews")
	}
}
