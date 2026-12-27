package client_test

import (
	"net/http"
	"testing"

	"github.com/meshploy/packages/client"
)

func TestAuthorizationHeaderSent(t *testing.T) {
	var gotHeader string
	srv := newServer(t, []routeHandler{
		{
			method: "GET",
			path:   "/api/v1/orgs",
			fn: func(w http.ResponseWriter, r *http.Request) {
				gotHeader = r.Header.Get("Authorization")
				writeJSON(w, []any{})
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "my-jwt-token")
	c.ListOrgs()

	if gotHeader != "Bearer my-jwt-token" {
		t.Errorf("want Authorization: Bearer my-jwt-token, got %q", gotHeader)
	}
}

func TestAuthorizationHeaderOmittedWhenEmpty(t *testing.T) {
	var gotHeader string
	srv := newServer(t, []routeHandler{
		{
			method: "POST",
			path:   "/api/v1/auth/login",
			fn: func(w http.ResponseWriter, r *http.Request) {
				gotHeader = r.Header.Get("Authorization")
				writeJSON(w, map[string]any{"token": "jwt"})
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "") // no token
	c.Login("u@example.com", "pass")

	if gotHeader != "" {
		t.Errorf("expected no Authorization header for unauthenticated call, got %q", gotHeader)
	}
}

func TestDecodeInvalidJSON(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "GET",
			path:   "/api/v1/orgs",
			fn: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte("not valid json {"))
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "token")
	_, err := c.ListOrgs()
	if err == nil {
		t.Fatal("expected decode error, got nil")
	}
}

func TestDoNoContent_ErrorOnHTTP4xx(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "DELETE",
			path:   "/api/v1/orgs/" + testOrg + "/nodes/gone",
			fn: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, `{"title":"not found"}`, http.StatusNotFound)
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "token")
	_, err := c.DeleteNode(testOrg, "gone")
	if err == nil {
		t.Fatal("expected error on 404, got nil")
	}
}

// DeleteNode reports a removal still waiting for Headscale, and reads an older
// server's 204 as removed.
func TestDeleteNodeReportsAPendingRemoval(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "DELETE",
			path:   "/api/v1/orgs/" + testOrg + "/nodes/waiting",
			fn: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"removed":false,"error":"Headscale is down"}`))
			},
		},
		{
			method: "DELETE",
			path:   "/api/v1/orgs/" + testOrg + "/nodes/old",
			fn: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "token")
	res, err := c.DeleteNode(testOrg, "waiting")
	if err != nil || res.Removed || res.Error != "Headscale is down" {
		t.Fatalf("waiting removal: %+v, %v", res, err)
	}
	res, err = c.DeleteNode(testOrg, "old")
	if err != nil || !res.Removed {
		t.Fatalf("204 from an older server: %+v, %v", res, err)
	}
}

func TestLogin(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "POST",
			path:   "/api/v1/auth/login",
			fn: func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, map[string]any{"token": "jwt-abc", "totp_required": false})
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "")
	out, err := c.Login("user@example.com", "pass")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Token != "jwt-abc" {
		t.Errorf("want token %q, got %q", "jwt-abc", out.Token)
	}
	if out.TOTPRequired {
		t.Error("TOTPRequired should be false")
	}
}

func TestLogin_TOTPRequired(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "POST",
			path:   "/api/v1/auth/login",
			fn: func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, map[string]any{"token": "", "totp_required": true, "mfa_token": "mfa-xyz"})
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "")
	out, err := c.Login("user@example.com", "pass")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !out.TOTPRequired {
		t.Error("expected TOTPRequired=true")
	}
	if out.MFAToken != "mfa-xyz" {
		t.Errorf("want mfa_token %q, got %q", "mfa-xyz", out.MFAToken)
	}
}

func TestLogin_BadCredentials(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "POST",
			path:   "/api/v1/auth/login",
			fn: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, `{"title":"unauthorized"}`, http.StatusUnauthorized)
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "")
	_, err := c.Login("bad@example.com", "wrong")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestListOrgs(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "GET",
			path:   "/api/v1/orgs",
			fn: func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, []map[string]string{
					{"id": "o1", "name": "Acme", "slug": "acme"},
					{"id": "o2", "name": "Beta", "slug": "beta"},
				})
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "token")
	orgs, err := c.ListOrgs()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(orgs) != 2 {
		t.Errorf("want 2 orgs, got %d", len(orgs))
	}
	if orgs[0].Slug != "acme" {
		t.Errorf("want slug %q, got %q", "acme", orgs[0].Slug)
	}
}

func TestListNodes(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "GET",
			path:   "/api/v1/orgs/" + testOrg + "/nodes",
			fn: func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, []map[string]string{
					{"id": "n1", "name": "gw", "k3s_role": "server", "status": "healthy"},
				})
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "token")
	nodes, err := c.ListNodes(testOrg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes) != 1 {
		t.Errorf("want 1 node, got %d", len(nodes))
	}
	if nodes[0].K3sRole != "server" {
		t.Errorf("want k3s_role=server, got %q", nodes[0].K3sRole)
	}
}

func TestDeleteNode(t *testing.T) {
	called := false
	srv := newServer(t, []routeHandler{
		{
			method: "DELETE",
			path:   "/api/v1/orgs/" + testOrg + "/nodes/n1",
			fn: func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "token")
	if _, err := c.DeleteNode(testOrg, "n1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called {
		t.Error("DELETE endpoint was not called")
	}
}

func TestGetRegistrationToken(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "GET",
			path:   "/api/v1/orgs/" + testOrg + "/node-registration-token",
			fn: func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, map[string]string{"token": "mreg-abc123"})
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "token")
	tok, err := c.GetRegistrationToken(testOrg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tok != "mreg-abc123" {
		t.Errorf("want %q, got %q", "mreg-abc123", tok)
	}
}

func TestRotateRegistrationToken(t *testing.T) {
	srv := newServer(t, []routeHandler{
		{
			method: "POST",
			path:   "/api/v1/orgs/" + testOrg + "/node-registration-token",
			fn: func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, map[string]string{"token": "mreg-newtoken"})
			},
		},
	})
	defer srv.Close()

	c := client.New(srv.URL, "token")
	tok, err := c.RotateRegistrationToken(testOrg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tok != "mreg-newtoken" {
		t.Errorf("want %q, got %q", "mreg-newtoken", tok)
	}
}

func TestStatusErrorReadsAsASentence(t *testing.T) {
	for _, c := range []struct {
		name string
		code int
		body string
		want string
	}{
		{"the API's sentence", 409, `{"$schema":"https://x/ErrorModel.json","title":"Conflict","status":409,"detail":"previews are not on for this project"}`,
			"previews are not on for this project"},
		{"what is wrong with each field, never its value", 422, `{"title":"Unprocessable Entity","detail":"validation failed","errors":[{"message":"expected length >= 8","location":"body.password","value":"hunter2"},{"message":"expected boolean","location":"body.on"}]}`,
			"validation failed: expected length >= 8 (body.password), expected boolean (body.on)"},
		{"a cause the sentence already gives", 500, `{"detail":"could not save: disk full","errors":[{"message":"disk full"}]}`,
			"could not save: disk full"},
		{"a title alone", 404, `{"title":"Not Found","status":404}`, "HTTP 404: Not Found"},
		{"the router's plain text", 404, "404 page not found\n", "HTTP 404: 404 page not found"},
		{"JSON of another shape", 400, `{"error":"no"}`, `HTTP 400: {"error":"no"}`},
		{"nothing", 502, "", "HTTP 502"},
	} {
		if got := (&client.StatusError{Code: c.code, Body: c.body}).Error(); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSetEnvVarsSaysWhyItWasRefused(t *testing.T) {
	srv := newServer(t, []routeHandler{{
		method: "PATCH",
		path:   "/api/v1/orgs/" + testOrg + "/projects/" + testProject + "/services/" + testService,
		fn: func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"detail":"you may not change this service"}`, http.StatusForbidden)
		},
	}})
	defer srv.Close()

	err := client.New(srv.URL, "token").SetEnvVars(testOrg, testProject, testService, "A=1")
	if err == nil || err.Error() != "you may not change this service" {
		t.Fatalf("got %v", err)
	}
}
