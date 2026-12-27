package cmd

import (
	"bufio"
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/meshploy/apps/cli/internal/config"
	"github.com/meshploy/packages/client"
)

const memberTestOrg = "00000000-0000-0000-0000-000000000001"

// memberAPI is a stub of what `member remove` reads and calls. confirmed says
// whether the credential counts as confirmed; reauth confirms it.
type memberAPI struct {
	me        string // who is signed in; empty, ann
	confirmed bool
	totp      bool           // the person uses two-factor
	lastOrg   bool           // leaving ends the credential, as in one's only organisation
	removed   map[string]any // the body the removal arrived with
	took      string         // what the server answers it took; empty, a server from before that says nothing
	reauths   []map[string]string
}

func newMemberAPI(t *testing.T, api *memberAPI) *client.Client {
	t.Helper()
	base := "/api/v1/orgs/" + memberTestOrg
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == base+"/members":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"user_id": "u-bob", "user_name": "bob", "user_email": "bob@example.test", "role": "member"},
				{"user_id": "u-ann", "user_name": "ann", "user_email": "ann@example.test", "role": "admin"},
				{"user_id": "u-eve", "user_name": "bob@example.test", "user_email": "eve@example.test", "role": "member"},
				{"user_id": "a-bot", "user_name": "deploy-bot", "user_email": "", "role": "member"},
			})
		case r.Method == "GET" && r.URL.Path == base+"/nodes":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "n-laptop", "name": "bob-laptop", "display_name": "Bob's MacBook", "owner_id": "u-bob", "mesh_role": "mesh"},
				{"id": "n-phone", "name": "bob-phone", "owner_id": "u-bob", "mesh_role": "mesh", "os": "phone"},
				{"id": "n-worker", "name": "worker-1", "owner_id": "u-bob", "mesh_role": "workload"},
				{"id": "n-ann", "name": "ann-mac", "owner_id": "u-ann", "mesh_role": "mesh"},
			})
		case r.Method == "GET" && r.URL.Path == base+"/agents":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "a-bot", "name": "deploy-bot", "tokens": []map[string]any{
				{"id": "t-prod", "name": "lovable-prod", "created_by": "u-bob"},
				{"id": "t-old", "name": "old", "created_by": "u-bob", "revoked_at": "2026-01-01T00:00:00Z"},
				{"id": "t-ann", "name": "ann-ci", "created_by": "u-ann"},
			}}})
		case r.URL.Path == "/api/v1/me" && api.lastOrg && api.removed != nil:
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method == "GET" && r.URL.Path == "/api/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": cmp.Or(api.me, "u-ann"), "totp_enabled": api.totp})
		case r.Method == "POST" && r.URL.Path == "/api/v1/me/reauth":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			api.reauths = append(api.reauths, body)
			api.confirmed = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "DELETE" && r.URL.Path == base+"/members/u-bob":
			if !api.confirmed {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"title":"Reauthentication required","status":403,"detail":"confirm it's you"}`)
				return
			}
			api.removed = map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&api.removed)
			if api.took == "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_, _ = io.WriteString(w, api.took)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return client.New(srv.URL, "mcli-test")
}

func answers(lines ...string) *bufio.Scanner {
	return bufio.NewScanner(strings.NewReader(strings.Join(lines, "\n") + "\n"))
}

func TestTheMachinesAndTokensNamedGoWithThem(t *testing.T) {
	api := &memberAPI{confirmed: true}
	c := newMemberAPI(t, api)
	_, err := removeMember(c, memberTestOrg, "bob@example.test", memberRemoval{
		machines: []string{"bob-laptop"}, tokens: []string{"t-prod"}, yes: true,
	}, false, answers())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"remove_nodes": []any{"n-laptop"}, "revoke_agent_tokens": []any{"t-prod"}}
	if !reflect.DeepEqual(api.removed, want) {
		t.Errorf("sent %v, want %v", api.removed, want)
	}
}

func TestAPersonConfirmsItIsThemOnATerminal(t *testing.T) {
	// One question: the code with two-factor on, else the password, which may be six digits.
	for typed, want := range map[string]map[string]string{
		"123456": {"password": "123456", "code": ""},
		"654321": {"password": "", "code": "654321"},
	} {
		totp := want["code"] != ""
		api := &memberAPI{totp: totp}
		c := newMemberAPI(t, api)
		if _, err := removeMember(c, memberTestOrg, "bob", memberRemoval{machines: []string{"bob-laptop"}}, true, answers("y", typed)); err != nil {
			t.Fatalf("%s: %v", typed, err)
		}
		if len(api.reauths) != 1 || !reflect.DeepEqual(api.reauths[0], want) {
			t.Errorf("%s: confirmed with %v, want %v", typed, api.reauths, want)
		}
		if api.removed == nil {
			t.Errorf("%s: not removed after confirming", typed)
		}
	}
}

// A script is told what it lacks: --yes, then a confirmation or an agent allowed to do it.
func TestWithoutATerminalItSaysWhatToUse(t *testing.T) {
	api := &memberAPI{}
	c := newMemberAPI(t, api)
	for want, named := range map[string]memberRemoval{"--yes": {}, "MESHPLOY_TOKEN=magt-": {yes: true}, "meshploy auth confirm": {yes: true}} {
		if _, err := removeMember(c, memberTestOrg, "bob", named, false, answers("hunter2")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want it to name %s", err, want)
		}
	}
	if len(api.reauths) != 0 || api.removed != nil {
		t.Error("it confirmed or removed without a terminal")
	}
}

// Giving up on the questions, or no to the last one, removes nobody.
func TestNobodyIsRemovedWithoutAYes(t *testing.T) {
	for _, typed := range [][]string{nil, {"y"}, {"y", "y"}, {"n", "n", "n"}} {
		api := &memberAPI{confirmed: true}
		said, err := removeMember(newMemberAPI(t, api), memberTestOrg, "bob", memberRemoval{}, true, answers(typed...))
		if err != nil || said != "Aborted." || api.removed != nil {
			t.Errorf("typed %v: said %q, %v, removed %v", typed, said, err, api.removed)
		}
	}
}

// Leaving the organisation the login was set to unsets it; removing someone
// else, or a login that is not the saved one, leaves it.
func TestLeavingUnsetsTheSavedOrganisation(t *testing.T) {
	saved := loadedCfg
	t.Cleanup(func() { loadedCfg = saved })
	for name, c := range map[string]struct {
		me, token, want string
		lastOrg         bool
	}{
		"leaving":              {"u-bob", "mcli-test", "", false},
		"leaving the last one": {"u-bob", "mcli-test", "", true},
		"removing another":     {"u-ann", "mcli-test", memberTestOrg, false},
		"with another's login": {"u-bob", "magt-ci", memberTestOrg, false},
	} {
		t.Setenv("HOME", t.TempDir())
		if err := config.Save(&config.Config{APIURL: "https://home.test", Token: "mcli-test", OrgID: memberTestOrg}); err != nil {
			t.Fatal(err)
		}
		loadedCfg = &config.Config{Token: c.token}
		if _, err := removeMember(newMemberAPI(t, &memberAPI{confirmed: true, me: c.me, lastOrg: c.lastOrg}), memberTestOrg, "bob", memberRemoval{yes: true}, false, answers()); err != nil {
			t.Fatal(err)
		}
		if cfg, err := config.Load(); err != nil || cfg.OrgID != c.want {
			t.Errorf("%s: saved organisation %q, %v; want %q", name, cfg.OrgID, err, c.want)
		}
	}
}

func TestOnATerminalEachOfTheirsIsOffered(t *testing.T) {
	api := &memberAPI{confirmed: true}
	// bob-laptop: yes; lovable-prod: nothing typed, so it stays; bob goes.
	if _, err := removeMember(newMemberAPI(t, api), memberTestOrg, "bob", memberRemoval{}, true, answers("y", "", "y")); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"remove_nodes": []any{"n-laptop"}}
	if !reflect.DeepEqual(api.removed, want) {
		t.Errorf("sent %v, want %v", api.removed, want)
	}
}

func TestOnlyTheirsCanBeNamed(t *testing.T) {
	api := &memberAPI{confirmed: true}
	for _, named := range []memberRemoval{{machines: []string{"ann-mac"}}, {machines: []string{"worker-1"}}, {tokens: []string{"ann-ci"}}, {tokens: []string{"old"}}} {
		if _, err := removeMember(newMemberAPI(t, api), memberTestOrg, "bob", named, false, answers()); err == nil {
			t.Errorf("%+v: accepted", named)
		}
	}
	if api.removed != nil {
		t.Error("removed despite a name that is not theirs")
	}
}

func TestAMachineIsShownWithItsDisplayName(t *testing.T) {
	_, err := removeMember(newMemberAPI(t, &memberAPI{confirmed: true}), memberTestOrg, "bob", memberRemoval{machines: []string{"nope"}}, false, answers())
	if err == nil || !strings.Contains(err.Error(), "bob-laptop (Bob's MacBook)") {
		t.Fatalf("got %v, want their machine named with its display name", err)
	}
}

// An email names whose it is, whatever someone else chose as a username.
func TestAnEmailWinsOverAUsernameSpelledLikeIt(t *testing.T) {
	api := &memberAPI{confirmed: true}
	if _, err := removeMember(newMemberAPI(t, api), memberTestOrg, "bob@example.test", memberRemoval{yes: true}, false, answers()); err != nil || api.removed == nil {
		t.Fatalf("got %v, removed %v; want bob removed", err, api.removed)
	}
}

// An agent is refused before any question, and before asking for a code.
func TestAnAgentIsRefusedAtOnce(t *testing.T) {
	api := &memberAPI{}
	_, err := removeMember(newMemberAPI(t, api), memberTestOrg, "deploy-bot", memberRemoval{}, true, answers("y", "hunter2"))
	if err == nil || !strings.Contains(err.Error(), "Connectors page") || len(api.reauths) != 0 {
		t.Fatalf("got %v, confirmed %v; want a refusal naming the Connectors page", err, api.reauths)
	}
}

// Leaving is said to be leaving, with what it ends, before and after.
func TestLeavingSaysYouMayBeSignedOut(t *testing.T) {
	question := func(me string) (string, string) {
		out := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		said, err := removeMember(newMemberAPI(t, &memberAPI{confirmed: true, me: me}), memberTestOrg, "bob", memberRemoval{}, true, answers("n", "n", "y"))
		os.Stdout = out
		_ = w.Close()
		if err != nil {
			t.Fatal(err)
		}
		asked, _ := io.ReadAll(r)
		return string(asked), said
	}
	if asked, said := question("u-bob"); !strings.Contains(asked, "Leave the organisation?") || !strings.Contains(asked, "signed out") || !strings.Contains(said, "signed out") {
		t.Errorf("leaving asked %q, said %q", asked, said)
	}
	if asked, said := question("u-ann"); !strings.Contains(asked, "Remove bob (bob@example.test)") || strings.Contains(said, "signed out") {
		t.Errorf("removing someone else asked %q, said %q", asked, said)
	}
}

// What the server did not take is named, with where to remove it: all of it
// on a server from before, which removes the person alone.
func TestWhatStaysIsSaid(t *testing.T) {
	named := memberRemoval{machines: []string{"bob-laptop"}, tokens: []string{"t-prod"}, yes: true}
	for took, want := range map[string]string{
		`{"removed_nodes":["n-laptop"],"revoked_agent_tokens":["t-prod"]}`: "Removed bob from the organisation. What leaves the mesh does so within a minute, or once Headscale answers.",
		"": "Removed bob from the organisation. Still on the mesh: bob-laptop (Bob's MacBook). An admin can remove them on the Nodes page. Still working: lovable-prod (deploy-bot). An admin can revoke them on the Connectors page.",
	} {
		said, err := removeMember(newMemberAPI(t, &memberAPI{confirmed: true, took: took}), memberTestOrg, "bob", named, false, answers())
		if err != nil || said != want {
			t.Errorf("answered %q: said %q, %v; want %q", took, said, err, want)
		}
	}
}
