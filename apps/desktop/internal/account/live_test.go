package account

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"testing"
	"time"
)

// TestLiveAccountPlane signs in to a running account plane, playing the
// browser: it signs up, approves the app as the approval page does, and goes
// to the redirect. Set MESHPLOY_ACCOUNT_LIVE to the plane's address (one with
// insecure cookies and open sign-up, run for this).
func TestLiveAccountPlane(t *testing.T) {
	base := os.Getenv("MESHPLOY_ACCOUNT_LIVE")
	if base == "" {
		t.Skip("MESHPLOY_ACCOUNT_LIVE is not set")
	}
	ctx := context.Background()
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Timeout: 30 * time.Second}
	post := func(path string, body any) map[string]any {
		b, _ := json.Marshal(body)
		resp, err := browser.Post(base+path, "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if resp.StatusCode/100 != 2 {
			t.Fatalf("%s answered %s: %v", path, resp.Status, out)
		}
		return out
	}
	post("/api/v1/auth/signup", map[string]string{"email": "desktop-" + random(4) + "@example.com",
		"name": "Desktop Test", "password": "a long test password " + random(8)})

	a, err := Begin(ctx, base, "Meshploy app on live test", Client{})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(a.URL)
	q := u.Query()

	// Denied first: the app hears it, and a new sign-in reuses the client.
	deny := post("/api/v1/agent-apps/authorize", map[string]any{"client_id": q.Get("client_id"),
		"redirect_uri": q.Get("redirect_uri"), "code_challenge": q.Get("code_challenge"),
		"code_challenge_method": "S256", "state": q.Get("state"), "approve": false})
	if _, err := browser.Get(deny["redirect"].(string)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Finish(ctx); !errors.Is(err, ErrDenied) {
		t.Fatalf("a denial: %v", err)
	}

	a, err = Begin(ctx, base, "Meshploy app on live test", a.Client)
	if err != nil {
		t.Fatal(err)
	}
	u, _ = url.Parse(a.URL)
	q = u.Query()
	if q.Get("client_id") != a.Client.ID {
		t.Fatalf("registered again")
	}
	ok := post("/api/v1/agent-apps/authorize", map[string]any{"client_id": q.Get("client_id"),
		"redirect_uri": q.Get("redirect_uri"), "code_challenge": q.Get("code_challenge"),
		"code_challenge_method": "S256", "state": q.Get("state"), "approve": true})
	resp, err := browser.Get(ok["redirect"].(string))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	tok, err := a.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}

	ws, err := Workspaces(ctx, base, tok.Access)
	if err != nil {
		t.Fatalf("workspaces: %v", err)
	}
	t.Logf("%d workspaces", len(ws))
	text, err := CallTool(ctx, base, tok.Access, "list_workspaces", map[string]any{})
	t.Logf("list_workspaces said: %.120s (%v)", text, err)

	t2, err := Refresh(ctx, base, a.Client, tok.Refresh)
	if err != nil || t2.Access == "" || t2.Access == tok.Access {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := Workspaces(ctx, base, t2.Access); err != nil {
		t.Fatalf("workspaces after refresh: %v", err)
	}
	if _, err := Refresh(ctx, base, a.Client, tok.Refresh); !errors.Is(err, ErrSignedOut) {
		t.Logf("reusing a refresh token: %v", err)
	}
}
