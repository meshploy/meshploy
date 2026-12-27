package client_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/meshploy/packages/client"
)

// theirs is what the client reads as u-bob's from a server answering nodes and
// agents, agents with status.
func theirs(t *testing.T, nodes, agents string, status int) client.Belongings {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/nodes") {
			_, _ = w.Write([]byte(nodes))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(agents))
	}))
	defer srv.Close()
	b, err := client.New(srv.URL, "t").Theirs("org", "u-bob")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Who made the agent tokens is not always told: to a member who leaves, and
// by an older server. It is said rather than read as there being none.
func TestAgentTokensThatCannotBeToldApartAreSaid(t *testing.T) {
	laptop := `[{"id":"n1","name":"laptop","owner_id":"u-bob","mesh_role":"mesh"}]`
	for name, got := range map[string]client.Belongings{
		"a member leaving": theirs(t, laptop, `{"title":"Forbidden","detail":"insufficient permissions"}`, http.StatusForbidden),
		"an older server":  theirs(t, laptop, `[{"id":"a","name":"bot","tokens":[{"id":"t","name":"ci"}]}]`, http.StatusOK),
	} {
		said := got.Removed("bob", client.MemberLeaving{Nodes: []string{"n1"}})
		if len(got.Machines) != 1 || len(got.Tokens) != 0 || !strings.Contains(said, "Any other agent token they created still works") {
			t.Errorf("%s: %+v, said %q; want their laptop, and that tokens may remain", name, got, said)
		}
	}
}

func TestAMachineAlreadyLeavingIsNotOffered(t *testing.T) {
	got := theirs(t, `[{"id":"n1","name":"old-mac","owner_id":"u-bob","mesh_role":"mesh","removal_requested_at":"2020-01-01T00:00:00Z"}]`, `[]`, http.StatusOK)
	if len(got.Machines) != 0 {
		t.Fatalf("got %+v, want nothing to choose", got)
	}
}

// An answer cut short is not read as nothing having gone.
func TestAnUnreadableAnswerIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"removed_nodes":["n-`)) }))
	defer srv.Close()
	if took, err := client.New(srv.URL, "t").RemoveMember("org", "u", client.MemberLeaving{}); err == nil || !strings.Contains(err.Error(), "removed") {
		t.Fatalf("got %+v, %v; want an error saying they were removed", took, err)
	}
}

func TestATokenThatWorksNoMoreIsNotOffered(t *testing.T) {
	got := theirs(t, `[]`, `[{"id":"a","name":"bot","tokens":[
		{"id":"t-old","name":"old","created_by":"u-bob","expires_at":"2020-01-01T00:00:00Z"},
		{"id":"t-gone","name":"gone","created_by":"u-bob","revoked_at":"2020-01-01T00:00:00Z"},
		{"id":"t-ci","name":"ci","created_by":"u-bob","expires_at":"2999-01-01T00:00:00Z"}]}]`, http.StatusOK)
	if len(got.Tokens) != 1 || got.Tokens[0].ID != "t-ci" || got.TokensUnknown {
		t.Fatalf("got %+v, want ci alone", got)
	}
}

// A name is the whole name: never the start of another's, and a machine's
// display name is one.
func TestAnItemIsNamedByItsExactName(t *testing.T) {
	got := theirs(t, `[{"id":"n1","name":"mac-1","display_name":"Bob's MacBook","owner_id":"u-bob","mesh_role":"mesh"}]`,
		`[{"id":"a","name":"bot","tokens":[{"id":"t-old","name":"ci (old)","created_by":"u-bob"}]}]`, http.StatusOK)
	if ids, err := client.Pick(got.Tokens, []string{"ci"}, "agent tokens"); err == nil {
		t.Errorf("ci picked %v, which is ci (old)", ids)
	}
	for _, name := range []string{"ci (old)", "ci (old) (bot)", "t-old"} {
		if ids, err := client.Pick(got.Tokens, []string{name}, "agent tokens"); err != nil || len(ids) != 1 {
			t.Errorf("%s: picked %v, %v", name, ids, err)
		}
	}
	for _, name := range []string{"mac-1", "Bob's MacBook", "mac-1 (Bob's MacBook)", "n1"} {
		if ids, err := client.Pick(got.Machines, []string{name}, "machines"); err != nil || len(ids) != 1 {
			t.Errorf("%s: picked %v, %v", name, ids, err)
		}
	}
}

// A name two tokens share names neither: one of them would stay working.
func TestAnAmbiguousNameIsRefused(t *testing.T) {
	items := []client.Leaving{{ID: "a", Names: []string{"deploy"}, Label: "deploy (ci)"}, {ID: "b", Names: []string{"deploy"}, Label: "deploy (bot)"}}
	// Refused with what it names, each by its full name and its id.
	if ids, err := client.Pick(items, []string{"deploy"}, "agent tokens"); err == nil || !strings.Contains(err.Error(), "deploy (ci) a") || !strings.Contains(err.Error(), "deploy (bot) b") {
		t.Fatalf("picked %v, %v; want a refusal naming deploy (ci) a and deploy (bot) b", ids, err)
	}
	if ids, err := client.Pick(items, []string{"deploy (ci)"}, "agent tokens"); err != nil || len(ids) != 1 || ids[0] != "a" {
		t.Fatalf("picked %v, %v; want a", ids, err)
	}
	// A name that is one item's whole name names it, whatever starts the same.
	machines := []client.Leaving{{ID: "m1", Names: []string{"mac"}, Label: "mac"}, {ID: "m2", Names: []string{"mac", "Work Mac"}, Label: "mac (Work Mac)"}}
	if ids, err := client.Pick(machines, []string{"mac"}, "machines"); err != nil || len(ids) != 1 || ids[0] != "m1" {
		t.Fatalf("picked %v, %v; want m1", ids, err)
	}
	// Two carrying the same whole name are told apart by their ids alone.
	twins := []client.Leaving{{ID: "t1", Label: "ci (bot)"}, {ID: "t2", Label: "ci (bot)"}}
	if ids, err := client.Pick(twins, []string{"ci (bot)"}, "agent tokens"); err == nil || !strings.Contains(err.Error(), "t1") || !strings.Contains(err.Error(), "t2") {
		t.Fatalf("picked %v, %v; want a refusal naming both ids", ids, err)
	}
}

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

// Everything of theirs the server did not say it took is named as still in
// place: all of it on a server from before it said, which removes the person.
func TestWhatDidNotGoIsSaid(t *testing.T) {
	bob := client.Belongings{
		Machines: []client.Leaving{{ID: "n-1", Label: "laptop"}, {ID: "n-2", Label: "desk"}},
		Tokens:   []client.Leaving{{ID: "t-1", Label: "ci (bot)"}},
	}
	for reply, want := range map[string]string{
		"": "Removed bob from the organisation. Still on the mesh: laptop, desk. An admin can remove them on the Nodes page. Still working: ci (bot). An admin can revoke them on the Connectors page.",
		`{"removed_nodes":["n-1"],"revoked_agent_tokens":["t-1"]}`:       "Removed bob from the organisation. What leaves the mesh does so within a minute, or once Headscale answers. Still on the mesh: desk. An admin can remove them on the Nodes page.",
		`{"removed_nodes":["n-1","n-2"],"revoked_agent_tokens":["t-1"]}`: "Removed bob from the organisation. What leaves the mesh does so within a minute, or once Headscale answers.",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if reply == "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_, _ = w.Write([]byte(reply))
		}))
		took, err := client.New(srv.URL, "t").RemoveMember("org", "u", client.MemberLeaving{})
		srv.Close()
		if said := bob.Removed("bob", took); err != nil || said != want {
			t.Errorf("answered %q: said %q, %v; want %q", reply, said, err, want)
		}
	}
}
