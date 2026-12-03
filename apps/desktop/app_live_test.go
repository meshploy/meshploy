package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/meshploy/apps/desktop/internal/discover"
	"github.com/meshploy/apps/desktop/internal/signin"
	"github.com/meshploy/apps/desktop/internal/spaces"
)

// The app's flow against a real local install, with no window: hear it on
// the network, add it (its authority checked against the announcement), sign
// in (approved as the browser would, by a person signed in to its console),
// and list what that person can open.
//
// MESHPLOY_LIVE_CONSOLE, MESHPLOY_LIVE_EMAIL and MESHPLOY_LIVE_PASSWORD name
// the install and a person on it.
func TestFlowLive(t *testing.T) {
	console := os.Getenv("MESHPLOY_LIVE_CONSOLE")
	if console == "" {
		t.Skip("MESHPLOY_LIVE_CONSOLE is not set")
	}
	store, err := spaces.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(store)
	a.ctx = context.Background()

	found, err := discover.Browse(a.ctx, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var box *discover.Found
	for i := range found {
		if found[i].ConsoleURL == console {
			box = &found[i]
		}
	}
	if box == nil {
		t.Fatalf("%s was not heard", console)
	}
	// The person compares the fingerprint the window shows with the one the
	// installer printed; here, the one the test was given.
	check, err := a.CheckFound(*box)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	sp, err := a.AddFound(*box, check.Fingerprint)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if !sp.Local || sp.Version == "" {
		t.Errorf("added: local %v, version %q", sp.Local, sp.Version)
	}
	// A fingerprint that is not the install's authority's is refused.
	if _, err := a.AddFound(*box, "00000000000000000000000000000000000000000000000000000000000000ff"); err == nil {
		t.Error("an authority that does not match the compared fingerprint was trusted")
	}

	c, err := store.Client(sp.Space)
	if err != nil {
		t.Fatal(err)
	}
	login, err := signin.Start(c, "Meshploy app live test")
	if err != nil {
		t.Fatalf("start sign-in: %v", err)
	}
	approve(t, sp.Space, login.UserCode)
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	token, err := signin.Wait(ctx, c, login)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if err := a.finishSignIn(sp.Space, token); err != nil {
		t.Fatal(err)
	}
	if v := a.Spaces()[0]; !v.SignedIn || v.OrgID == "" {
		t.Errorf("after sign-in: %+v", v)
	}
	apps, err := a.Reach(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("reachable: %+v", apps)
	if len(apps.Open)+len(apps.Paused) == 0 {
		t.Error("nothing to open")
	}
}

// approve does what the person does in the browser: signs in to the console
// and approves the code.
func approve(t *testing.T, sp spaces.Space, code string) {
	t.Helper()
	rt, _ := spaces.Transport(sp.CAPEM)
	hc := &http.Client{Transport: rt, Timeout: 20 * time.Second}
	body, _ := json.Marshal(map[string]string{"email": os.Getenv("MESHPLOY_LIVE_EMAIL"), "password": os.Getenv("MESHPLOY_LIVE_PASSWORD")})
	resp, err := hc.Post(sp.APIURL+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Token string `json:"token"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	req, _ := http.NewRequest(http.MethodPost, sp.APIURL+"/api/v1/cli/logins/"+code+"/approve", nil)
	req.Header.Set("Authorization", "Bearer "+out.Token)
	resp, err = hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("approve: %s", resp.Status)
	}
}
