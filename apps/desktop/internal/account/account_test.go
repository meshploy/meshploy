package account

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// plane is a stand-in account plane: registration, the token endpoint with
// PKCE checked, and a /mcp that answers list_workspaces as an event stream.
type plane struct {
	mu          sync.Mutex
	registered  int
	challenge   string
	redirect    string
	refreshUsed bool
}

func (p *plane) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/agent-apps/register", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RedirectURIs []string `json:"redirect_uris"`
			Method       string   `json:"token_endpoint_auth_method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Method != "none" || len(in.RedirectURIs) != 1 || !strings.HasPrefix(in.RedirectURIs[0], "http://127.0.0.1:") {
			t.Errorf("registration %+v", in)
		}
		p.mu.Lock()
		p.registered++
		p.redirect = in.RedirectURIs[0]
		p.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"client_id":"cid"}`)
	})
	mux.HandleFunc("/api/v1/agent-apps/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fail := func(code string) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"error":%q}`, code)
		}
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != p.challenge || r.PostForm.Get("code") != "the-code" ||
				r.PostForm.Get("redirect_uri") != p.redirect {
				fail("invalid_grant")
				return
			}
			fmt.Fprint(w, `{"access_token":"a1","refresh_token":"r1","expires_in":3600}`)
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != "r1" || p.refreshUsed {
				fail("invalid_grant")
				return
			}
			p.refreshUsed = true
			fmt.Fprint(w, `{"access_token":"a2","refresh_token":"r2","expires_in":3600}`)
		}
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer a1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		list := `[{"id":"w1","name":"Production","kind":"cloud","server":"acme","console_url":"https://acme.meshploy.cloud","connected":true}]`
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
			"result": map[string]any{"content": []map[string]any{{"type": "text", "text": list}}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
	})
	return mux
}

// approve plays the browser: it reads the approval page's address and goes
// to the redirect with a code, as the account plane sends it.
func approve(t *testing.T, p *plane, a *Approval, mutate func(url.Values)) *http.Response {
	t.Helper()
	u, _ := url.Parse(a.URL)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cid" {
		t.Fatalf("authorize request %v", q)
	}
	p.mu.Lock()
	p.challenge = q.Get("code_challenge")
	p.mu.Unlock()
	back := url.Values{"code": {"the-code"}, "state": {q.Get("state")}}
	if mutate != nil {
		mutate(back)
	}
	resp, err := http.Get(q.Get("redirect_uri") + "?" + back.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestSignInAndWorkspaces(t *testing.T) {
	p := &plane{}
	srv := httptest.NewServer(p.handler(t))
	defer srv.Close()
	ctx := context.Background()

	a, err := Begin(ctx, srv.URL, "Meshploy app on test", Client{})
	if err != nil {
		t.Fatal(err)
	}
	// An answer carrying another sign-in's state is turned away, and the
	// sign-in keeps waiting for its own.
	if resp := approve(t, p, a, func(v url.Values) { v.Set("state", "forged") }); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a forged state answered %d", resp.StatusCode)
	}
	approve(t, p, a, nil)
	tok, err := a.Finish(ctx)
	if err != nil || tok.Access != "a1" || tok.Refresh != "r1" {
		t.Fatalf("finish: %+v %v", tok, err)
	}

	ws, err := Workspaces(ctx, srv.URL, tok.Access)
	if err != nil || len(ws) != 1 || ws[0].ConsoleURL != "https://acme.meshploy.cloud" || !ws[0].Connected {
		t.Fatalf("workspaces: %+v %v", ws, err)
	}
	if _, err := Workspaces(ctx, srv.URL, "stale"); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("a stale token: %v", err)
	}

	// A second sign-in reuses the client and its port when the port is free.
	b, err := Begin(ctx, srv.URL, "Meshploy app on test", a.Client)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	if p.registered != 1 || b.Client != a.Client {
		t.Fatalf("registered %d times; client %+v then %+v", p.registered, a.Client, b.Client)
	}

	// Refresh works once; a used refresh token means signing in again.
	if t2, err := Refresh(ctx, srv.URL, a.Client, "r1"); err != nil || t2.Access != "a2" {
		t.Fatalf("refresh: %+v %v", t2, err)
	}
	if _, err := Refresh(ctx, srv.URL, a.Client, "r1"); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("a used refresh token: %v", err)
	}
}

func TestSignInRefused(t *testing.T) {
	p := &plane{}
	srv := httptest.NewServer(p.handler(t))
	defer srv.Close()
	a, err := Begin(context.Background(), srv.URL, "test", Client{})
	if err != nil {
		t.Fatal(err)
	}
	approve(t, p, a, func(v url.Values) { v.Del("code"); v.Set("error", "access_denied") })
	if _, err := a.Finish(context.Background()); !errors.Is(err, ErrDenied) {
		t.Fatalf("a refusal: %v", err)
	}
}

// An account lists its spaces on shared servers and gives a token to join
// one; a space whose limits leave no room says why.
func TestSpacesAndJoin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Params struct {
				Name      string            `json:"name"`
				Arguments map[string]string `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		result := map[string]any{}
		text := func(s string) []map[string]any { return []map[string]any{{"type": "text", "text": s}} }
		switch {
		case in.Params.Name == "list_spaces":
			result["content"] = text(`[{"id":"s1","name":"Noah","address":"noah.eu.meshploy.cloud","status":"ready","plan":"free","joinable":true}]`)
		case in.Params.Name == "join_space" && in.Params.Arguments["space"] == "s1" && in.Params.Arguments["label"] == "noah-laptop":
			result["content"] = text(`{"token":"mprov-abc","api_url":"https://api.pool.example","headscale_url":"https://hs.pool.example"}`)
		default:
			result["content"], result["isError"] = text("this space has 1 of its 1 computers: remove one first"), true
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	ctx := context.Background()

	list, err := Spaces(ctx, srv.URL, "a1")
	if err != nil || len(list) != 1 || list[0].ID != "s1" || !list[0].Joinable {
		t.Fatalf("spaces: %+v %v", list, err)
	}
	j, err := JoinSpace(ctx, srv.URL, "a1", "s1", "noah-laptop")
	if err != nil || j.Token != "mprov-abc" || j.HeadscaleURL != "https://hs.pool.example" {
		t.Fatalf("join: %+v %v", j, err)
	}
	if _, err := JoinSpace(ctx, srv.URL, "a1", "s1", "noah-desktop"); err == nil || !strings.Contains(err.Error(), "1 of its 1 computers") {
		t.Fatalf("over the limit: %v, want the reason", err)
	}
}
