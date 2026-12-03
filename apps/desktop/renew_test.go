package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/meshploy/apps/desktop/internal/spaces"
)

// A stand-in account plane that, as the real one, revokes the app when a
// refresh token is used twice, and accepts only the newest access token.
type renewPlane struct {
	mu        sync.Mutex
	access    string
	refresh   string
	renewals  atomic.Int32
	revoked   bool
	listCalls atomic.Int32
}

func (p *renewPlane) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/agent-apps/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.revoked || r.PostForm.Get("refresh_token") != p.refresh {
			p.revoked = true
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
		n := p.renewals.Add(1)
		p.access, p.refresh = fmt.Sprintf("a%d", n+1), fmt.Sprintf("r%d", n+1)
		time.Sleep(50 * time.Millisecond) // a renewal takes a moment
		fmt.Fprintf(w, `{"access_token":%q,"refresh_token":%q,"expires_in":3600}`, p.access, p.refresh)
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		ok := !p.revoked && r.Header.Get("Authorization") == "Bearer "+p.access
		p.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		p.listCalls.Add(1)
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{
			"content": []map[string]any{{"type": "text", "text": `[{"id":"w1","name":"Production","kind":"cloud","server":"acme","connected":true}]`}}}})
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
	})
	return mux
}

func TestRenewingOnceForManyCallers(t *testing.T) {
	p := &renewPlane{access: "a1", refresh: "r1"}
	srv := httptest.NewServer(p.handler())
	defer srv.Close()
	store, err := spaces.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sp, _ := store.Add(spaces.Space{Name: "Cloud", Kind: spaces.KindAccount, APIURL: srv.URL, ConsoleURL: srv.URL, AccountID: "acc"})
	_ = store.SignedInAccount(sp.ID, "stale", "r1", "cid", "http://127.0.0.1:1/callback")
	a := NewApp(store)
	a.ctx = context.Background()

	// The window and the tray, and a few more, all ask at once with an
	// access token the plane no longer takes.
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ws, err := a.Workspaces(sp.ID)
			if err == nil && len(ws) != 1 {
				err = fmt.Errorf("got %d spaces", len(ws))
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a caller failed: %v", err)
		}
	}
	if n := p.renewals.Load(); n != 1 || p.revoked {
		t.Fatalf("renewed %d times; revoked %v", n, p.revoked)
	}
	if store.Token(sp.ID) == "" {
		t.Fatal("signed out")
	}

	// Close to running out, it is renewed first, with no refused call.
	_ = store.SetAccessExpiry(sp.ID, time.Now().Add(time.Minute))
	before := p.listCalls.Load()
	if _, err := a.Workspaces(sp.ID); err != nil {
		t.Fatal(err)
	}
	if p.renewals.Load() != 2 || p.listCalls.Load() != before+1 {
		t.Fatalf("renewals %d, list calls %d", p.renewals.Load(), p.listCalls.Load()-before)
	}

	// And the list is kept, to show at once next time.
	if ws := a.CachedWorkspaces(sp.ID); len(ws) != 1 || ws[0].Name != "Production" {
		t.Fatalf("cache: %+v", ws)
	}
}
