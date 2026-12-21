package cmd

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/meshploy/apps/cli/internal/config"
	"github.com/spf13/cobra"
)

func TestCIGivesTheServerAndAnAgentTokenInItsEnvironment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/orgs" || r.Header.Get("Authorization") != "Bearer magt-ci" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": verifyTestOrg, "name": "Home"}})
	}))
	t.Cleanup(srv.Close)
	saved := loadedCfg
	t.Cleanup(func() { loadedCfg = saved })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MESHPLOY_ORG", "")
	// Someone's own login on the same machine: no part of it is the token's.
	if err := config.Save(&config.Config{APIURL: "https://home.test", Token: "mcli-own", OrgID: "o-own"}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("MESHPLOY_URL", srv.URL)
	t.Setenv("MESHPLOY_TOKEN", "magt-ci\n") // a secret read from a file ends its line
	initConfig()
	if loadedCfg.APIURL != srv.URL || loadedCfg.Token != "magt-ci" || orgID() != verifyTestOrg {
		t.Errorf("config %+v, org %q", loadedCfg, orgID())
	}

	// A missing secret is an empty variable: never the saved login in its place.
	t.Setenv("MESHPLOY_TOKEN", "")
	initConfig()
	if _, err := resolveOrg(); err == nil || !strings.Contains(err.Error(), "MESHPLOY_TOKEN is set but empty") {
		t.Errorf("an empty token: config %+v, %v; want to be told it is empty", loadedCfg, err)
	}

	// A node's registration token, which its install leaves in the same name,
	// is no login. The saved one stays, for its own server alone.
	for _, node := range []string{"mreg-abc", "mprov-abc"} {
		t.Setenv("MESHPLOY_TOKEN", node)
		initConfig()
		if loadedCfg.Token != "" || loadedCfg.OrgID != "" {
			t.Errorf("%s: the saved login goes to another server: %+v", node, loadedCfg)
		}
	}
	if err := checkLogin(); err == nil || !strings.Contains(err.Error(), "https://home.test") || !strings.Contains(err.Error(), srv.URL) {
		t.Errorf("a login set aside: %v, want both addresses named", err)
	}
	t.Setenv("MESHPLOY_URL", "https://home.test/")
	initConfig()
	if loadedCfg.Token != "mcli-own" || loadedCfg.OrgID != "o-own" {
		t.Errorf("the saved login on its own server: %+v", loadedCfg)
	}

	// With no login to fall back on, the token's kind is what is wrong.
	t.Run("a node's token alone", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		initConfig()
		if err := checkLogin(); err == nil || !strings.Contains(err.Error(), "a node's token") {
			t.Errorf("%v, want to be told it is no agent's key", err)
		}
	})

	// --api-url goes before MESHPLOY_URL, under the same rule.
	t.Cleanup(func() { cfgAPIURL = "" })
	cfgAPIURL = srv.URL
	initConfig()
	if err := checkLogin(); loadedCfg.Token != "" || err == nil || !strings.Contains(err.Error(), "MESHPLOY_TOKEN") {
		t.Errorf("--api-url sends the saved login to another server: %+v, %v", loadedCfg, err)
	}
	t.Setenv("MESHPLOY_URL", srv.URL)
	cfgAPIURL = "https://home.test/"
	initConfig()
	if loadedCfg.Token != "mcli-own" || loadedCfg.APIURL != "https://home.test" {
		t.Errorf("--api-url on the login's own server: %+v", loadedCfg)
	}
	t.Setenv("MESHPLOY_TOKEN", "magt-ci")
	cfgAPIURL = "https://mesh.test"
	initConfig()
	if loadedCfg.Token != "magt-ci" || loadedCfg.APIURL != "https://mesh.test" {
		t.Errorf("--api-url with a token given: %+v", loadedCfg)
	}
}

func TestATokenInTheEnvironmentNamesItsOrganisationWhenItHasSeveral(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "o-home", "name": "Home", "slug": "home"},
			{"id": "o-acme", "name": "Acme", "slug": "acme"},
		})
	}))
	t.Cleanup(srv.Close)
	saved := loadedCfg
	t.Cleanup(func() { loadedCfg = saved })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MESHPLOY_ORG", "")
	if err := config.Save(&config.Config{APIURL: srv.URL, Token: "mcli-x"}); err != nil {
		t.Fatal(err)
	}
	initConfig()

	if _, err := resolveOrg(); err == nil || !strings.Contains(err.Error(), "MESHPLOY_ORG") || !strings.Contains(err.Error(), "acme") {
		t.Errorf("several organisations and none named: %v, want to be asked for MESHPLOY_ORG", err)
	}
	// It goes before the saved one, and is asked for once a command.
	if err := config.Save(&config.Config{APIURL: srv.URL, Token: "mcli-x", OrgID: "o-home"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MESHPLOY_ORG", "acme")
	initConfig()
	asked = 0
	if first, again := orgID(), orgID(); first != "o-acme" || again != "o-acme" || asked != 1 {
		t.Errorf("MESHPLOY_ORG=acme: %q then %q, asked %d times", first, again, asked)
	}
}

func TestLoggingInTakesTheNamedOrganisationOrTheFirst(t *testing.T) {
	orgsOf := map[string][]map[string]any{
		"mcli-one":  {{"id": "o-home", "slug": "home"}},
		"mcli-many": {{"id": "o-home", "slug": "home"}, {"id": "o-acme", "slug": "acme"}},
	}
	var revoked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch {
		case r.URL.Path == "/api/v1/orgs":
			_ = json.NewEncoder(w).Encode(orgsOf[token])
		case r.Method == "DELETE" && r.URL.Path == "/api/v1/cli/session", r.Method == "POST" && r.URL.Path == "/api/v1/auth/logout":
			revoked = append(revoked, token)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	saved := func() string {
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		return cfg.OrgID
	}

	if err := saveLogin(srv.URL, "mcli-one", ""); err != nil || saved() != "o-home" {
		t.Errorf("a single organisation: %v, saved %q", err, saved())
	}
	// Several and none named: the first, as before --org existed.
	said := stdoutOf(t, func() error { return saveLogin(srv.URL, "mcli-many", "") })
	if saved() != "o-home" || !strings.Contains(said, "auth login --org") {
		t.Errorf("several and none named: saved %q, said %q; want the first, and how to choose", saved(), said)
	}
	if err := saveLogin(srv.URL, "mcli-many", "nowhere"); err == nil {
		t.Errorf("an organisation the login is not in was saved")
	}
	if len(revoked) != 1 || revoked[0] != "mcli-many" {
		t.Errorf("the login left unsaved was not revoked: %v", revoked)
	}
	if err := saveLogin(srv.URL, "mcli-many", "acme"); err != nil || saved() != "o-acme" {
		t.Errorf("--org acme: %v, saved %q", err, saved())
	}
	// A password login left unsaved is signed out too, whatever went wrong.
	if err := saveLogin(srv.URL, "eyJ-session", ""); err == nil || len(revoked) != 2 || revoked[1] != "eyJ-session" {
		t.Errorf("a password login in no organisation: %v, revoked %v", err, revoked)
	}
}

// --org reaches the saved login, before MESHPLOY_ORG.
func TestAPasswordLoginKeepsTheNamedOrganisation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			_, _ = io.WriteString(w, `{"token":"eyJ-session"}`)
			return
		}
		_, _ = io.WriteString(w, `[{"id":"o-home","slug":"home"},{"id":"o-acme","slug":"acme"},{"id":"o-beta","slug":"beta"}]`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MESHPLOY_ORG", "beta")
	stdin := os.Stdin // a terminal there would be asked for the password
	t.Cleanup(func() { os.Stdin = stdin })
	os.Stdin, _ = os.Open(os.DevNull)
	for flag, want := range map[string]string{"acme": "o-acme", "": "o-beta"} {
		cmd := &cobra.Command{}
		cmd.Flags().String("org", flag, "")
		cmd.Flags().String("email", "ann@example.test", "")
		if err := passwordLogin(cmd, bufio.NewScanner(strings.NewReader("password123\n")), srv.URL); err != nil {
			t.Fatal(err)
		}
		if cfg, err := config.Load(); err != nil || cfg.OrgID != want {
			t.Errorf("--org %q: saved %+v, %v; want %s", flag, cfg, err, want)
		}
	}
}

func TestWhoamiSaysWhatCommandsUse(t *testing.T) {
	saved := loadedCfg
	t.Cleanup(func() { loadedCfg = saved })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MESHPLOY_URL", "https://ci.test")
	t.Setenv("MESHPLOY_TOKEN", "magt-ci")
	t.Setenv("MESHPLOY_ORG", "acme")
	initConfig()
	said := stdoutOf(t, func() error { return whoamiCmd.RunE(whoamiCmd, nil) })
	for _, want := range []string{"https://ci.test", "magt-ci", "acme"} {
		if !strings.Contains(said, want) {
			t.Errorf("said %q, want %s in it", said, want)
		}
	}

	t.Setenv("MESHPLOY_ORG", "")
	initConfig()
	if said := stdoutOf(t, func() error { return whoamiCmd.RunE(whoamiCmd, nil) }); !strings.Contains(said, "MESHPLOY_ORG") {
		t.Errorf("no organisation named: said %q, want to be told which it is", said)
	}
	t.Setenv("MESHPLOY_TOKEN", "")
	initConfig()
	if said := stdoutOf(t, func() error { return whoamiCmd.RunE(whoamiCmd, nil) }); !strings.Contains(said, "not logged in") {
		t.Errorf("a missing token: said %q", said)
	}
}

// With --wait, a CI job is as green as the deployment it started, in the
// level its slug names.
func TestDeployWaitsForItsResult(t *testing.T) {
	status := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/projects"):
			_, _ = io.WriteString(w, `[{"id":"p-shop","name":"shop","slug":"shop"}]`)
		case strings.HasSuffix(r.URL.Path, "/environments"):
			_, _ = io.WriteString(w, `[{"project_id":"p-st","name":"staging","namespace":"shop-staging"}]`)
		case !strings.Contains(r.URL.Path, "/projects/p-st/"):
			t.Errorf("%s %s is not in staging", r.Method, r.URL.Path)
		case strings.HasSuffix(r.URL.Path, "/services"):
			_, _ = io.WriteString(w, `[{"id":"s-api","name":"api"}]`)
		case r.Method == "POST":
			_, _ = io.WriteString(w, `{"id":"d-1","status":"pending"}`)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "d-1", "status": status})
		}
	}))
	t.Cleanup(srv.Close)
	saved, project := loadedCfg, serviceProject
	t.Cleanup(func() {
		loadedCfg, serviceProject = saved, project
		_ = serviceDeployCmd.Flags().Set("wait", "false")
	})
	t.Setenv("MESHPLOY_ORG", "")
	loadedCfg = &config.Config{APIURL: srv.URL, Token: "magt-ci", OrgID: verifyTestOrg}
	serviceProject = "shop-staging"

	for _, c := range []struct {
		wait, status string
		fails        bool
	}{{"false", "failed", false}, {"true", "success", false}, {"true", "failed", true}} {
		status = c.status
		if err := serviceDeployCmd.Flags().Set("wait", c.wait); err != nil {
			t.Fatal(err)
		}
		if err := serviceDeployCmd.RunE(serviceDeployCmd, []string{"api"}); (err != nil) != c.fails {
			t.Errorf("--wait=%s, a deployment that ends %s: %v", c.wait, c.status, err)
		}
	}
}

// Logging out ends the login on the server, a password one as a browser one.
func TestLoggingOutEndsTheLoginOnTheServer(t *testing.T) {
	var ended []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ended = append(ended, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	for token, want := range map[string]string{"mcli-x": "DELETE /api/v1/cli/session", "eyJ-session": "POST /api/v1/auth/logout"} {
		ended = nil
		if err := config.Save(&config.Config{APIURL: srv.URL, Token: token}); err != nil {
			t.Fatal(err)
		}
		if err := logoutCmd.RunE(logoutCmd, nil); err != nil || strings.Join(ended, ", ") != want {
			t.Errorf("%s: %v, sent %v; want %s", token, err, ended, want)
		}
	}
}

// A server away for a moment (its own upgrade, a network cut) does not fail
// the job: the deployment goes on without the CLI, which finds it again.
func TestAFollowedDeploymentOutlastsACut(t *testing.T) {
	var answers []int // a status each, the last one for good; 0 is running, after a while; -1 no answer
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := answers[min(asked, len(answers)-1)]
		asked++
		switch code {
		case -1:
			panic(http.ErrAbortHandler)
		case 0:
			time.Sleep(60 * time.Millisecond)
			_, _ = io.WriteString(w, `{"id":"d-1","status":"running"}`)
		case 200:
			_, _ = io.WriteString(w, `{"id":"d-1","status":"success"}`)
		default:
			w.WriteHeader(code)
		}
	}))
	t.Cleanup(srv.Close)
	saved, every, patience := loadedCfg, followEvery, followPatience
	t.Cleanup(func() { loadedCfg, followEvery, followPatience = saved, every, patience })
	loadedCfg, followEvery = &config.Config{APIURL: srv.URL, Token: "magt-ci", OrgID: verifyTestOrg}, 0

	for _, c := range []struct {
		name     string
		patience time.Duration
		answers  []int
		asked    int // 0: any number of times
		lost     bool
	}{
		{"a short cut", time.Minute, []int{502, 429, 502, 200}, 4, false},
		// Any number: the transport asks again by itself on a kept connection.
		{"a connection cut", time.Minute, []int{-1, -1, -1, 200}, 0, false},
		{"two cuts, each short", 50 * time.Millisecond, []int{502, 0, 502, 200}, 4, false},
		{"a server that stays away", 50 * time.Millisecond, []int{502}, 0, true},
		// Refused is an answer: asking again changes nothing.
		{"a revoked key", time.Minute, []int{401}, 1, true},
		{"a deployment gone", time.Minute, []int{404}, 1, true},
	} {
		asked, answers, followPatience = 0, c.answers, c.patience
		err := followDeployment(apiClient(), "p", "s", "d-1")
		if (err != nil) != c.lost || (c.lost && !strings.Contains(err.Error(), "may still be running")) {
			t.Errorf("%s: %v", c.name, err)
		}
		if c.asked != 0 && asked != c.asked {
			t.Errorf("%s: asked %d times, want %d", c.name, asked, c.asked)
		}
	}
}

// MESHPLOY_URL is the server for a login too, and a bare domain there is
// told what is wrong rather than failing on its scheme.
func TestMeshployURLNamesTheServer(t *testing.T) {
	asked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = true
		if r.URL.Path == "/api/v1/orgs" {
			_, _ = io.WriteString(w, `[{"id":"o-home","slug":"home"}]`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	t.Cleanup(srv.Close)
	saved := loadedCfg
	t.Cleanup(func() { loadedCfg = saved })
	t.Setenv("HOME", t.TempDir())

	t.Setenv("MESHPLOY_URL", srv.URL)
	cmd := &cobra.Command{}
	cmd.Flags().String("url", "", "")
	if _, _ = findLoginServer(cmd, bufio.NewScanner(strings.NewReader(""))); !asked {
		t.Error("a login did not try the server MESHPLOY_URL names")
	}
	t.Setenv("MESHPLOY_URL", "http://127.0.0.1:1")
	t.Cleanup(func() { cfgAPIURL = "" })
	asked, cfgAPIURL = false, srv.URL
	if _, _ = findLoginServer(cmd, bufio.NewScanner(strings.NewReader(""))); !asked {
		t.Error("--api-url does not go before MESHPLOY_URL")
	}
	cfgAPIURL = ""

	// A login is saved under the API's address: another name of the same
	// server in MESHPLOY_URL would have every command refuse it.
	t.Setenv("MESHPLOY_URL", "https://console.example.com")
	login := func() error { return saveLogin(srv.URL, "mcli-x", "") }
	if warned := outputOf(t, &os.Stderr, login); !strings.Contains(warned, "MESHPLOY_URL="+srv.URL) {
		t.Errorf("warned %q, want the address to set", warned)
	}
	t.Setenv("MESHPLOY_URL", srv.URL+"/")
	if warned := outputOf(t, &os.Stderr, login); warned != "" {
		t.Errorf("warned %q of the login's own address", warned)
	}

	t.Setenv("MESHPLOY_URL", "example.com")
	t.Setenv("MESHPLOY_TOKEN", "magt-ci")
	initConfig()
	if err := checkLogin(); err == nil || !strings.Contains(err.Error(), "https://") {
		t.Errorf("a bare domain: %v, want to be told the full address", err)
	}
}

func TestLinkingALevelNamesIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/environments") {
			_, _ = io.WriteString(w, `[{"project_id":"p-st","name":"staging","namespace":"shop-staging"}]`)
			return
		}
		_, _ = io.WriteString(w, `[{"id":"p-shop","name":"shop","slug":"shop"}]`)
	}))
	t.Cleanup(srv.Close)
	saved := loadedCfg
	t.Cleanup(func() { loadedCfg = saved })
	t.Setenv("MESHPLOY_ORG", "")
	t.Chdir(t.TempDir())
	loadedCfg = &config.Config{APIURL: srv.URL, Token: "mcli-x", OrgID: verifyTestOrg}
	said := stdoutOf(t, func() error { return linkCmd.RunE(linkCmd, []string{"shop-staging"}) })
	if !strings.Contains(said, `"shop (staging)" (shop-staging)`) {
		t.Errorf("said %q, want the level named", said)
	}
	if link, err := config.LoadProjectLink(); err != nil || link.ProjectID != "p-st" {
		t.Errorf("linked to %+v, %v", link, err)
	}
}

// The real command, approved in a browser: --org is kept, and --url goes
// before MESHPLOY_URL.
func TestABrowserLoginKeepsTheNamedOrganisation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/login-info":
			_, _ = io.WriteString(w, `{}`)
		case "/api/v1/cli/logins":
			_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "d", "interval": 1, "expires_at": time.Now().Add(time.Minute)})
		case "/api/v1/cli/logins/token":
			_, _ = io.WriteString(w, `{"status":"approved","token":"mcli-new"}`)
		default:
			_, _ = io.WriteString(w, `[{"id":"o-home","slug":"home"},{"id":"o-acme","slug":"acme"}]`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MESHPLOY_URL", "http://127.0.0.1:1")
	t.Setenv("MESHPLOY_TOKEN", "magt-ci")
	for flag, v := range map[string]string{"url": srv.URL, "org": "acme", "no-browser": "true"} {
		f := loginCmd.Flags().Lookup(flag)
		if f == nil {
			t.Fatalf("auth login has no --%s", flag)
		}
		t.Cleanup(func() { _ = f.Value.Set(f.DefValue) })
		if err := f.Value.Set(v); err != nil {
			t.Fatal(err)
		}
	}
	warned := outputOf(t, &os.Stderr, func() error { return loginCmd.RunE(loginCmd, nil) })
	if cfg, err := config.Load(); err != nil || cfg.OrgID != "o-acme" || cfg.Token != "mcli-new" {
		t.Errorf("saved %+v, %v", cfg, err)
	}
	if !strings.Contains(warned, "MESHPLOY_TOKEN is set") || strings.Contains(warned, "refuse this login") {
		t.Errorf("warned %q, want to be told the login is not the one used", warned)
	}
}

// A login the server did not end is said, but not one it had already ended.
func TestALoginLeftOnTheServerIsSaid(t *testing.T) {
	code := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MESHPLOY_TOKEN", "mreg-node") // a node's own, not worth a warning
	for c, says := range map[int]bool{http.StatusInternalServerError: true, http.StatusUnauthorized: false} {
		code = c
		if err := config.Save(&config.Config{APIURL: srv.URL, Token: "eyJ-old"}); err != nil {
			t.Fatal(err)
		}
		out := outputOf(t, &os.Stderr, func() error { return logoutCmd.RunE(logoutCmd, nil) })
		unsaved := outputOf(t, &os.Stderr, func() error { _ = saveLogin(srv.URL, "mcli-x", ""); return nil })
		if (out != "") != says || (unsaved != "") != says {
			t.Errorf("HTTP %d: logout said %q, an unsaved login %q", c, out, unsaved)
		}
	}
}

// The console answers any address with its own page, which is no script to
// run on a server.
func TestTheConsolesPageIsNoScript(t *testing.T) {
	code, body := http.StatusOK, "<!doctype html><title>Meshploy</title>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	if got, err := downloadInstallScript(srv.URL, "t", ""); err == nil || !strings.Contains(err.Error(), "https://api.") {
		t.Errorf("took %q, %v; want to be told the API's address", got, err)
	}
	body = "#!/usr/bin/env bash\n"
	if got, err := downloadInstallScript(srv.URL, "t", ""); err != nil || got != body {
		t.Errorf("a script: %q, %v", got, err)
	}
	// A server that is down is not a wrong address.
	code = http.StatusBadGateway
	if _, err := downloadInstallScript(srv.URL, "t", ""); err == nil || !strings.Contains(err.Error(), "HTTP 502") || strings.Contains(err.Error(), "https://api.") {
		t.Errorf("a server away: %v", err)
	}
}

// A level's slug is read off the list, not guessed; a server that does not
// send it yet lists its projects as before.
func TestLevelsAreListedWithTheirSlugs(t *testing.T) {
	levels := `{"project_id":"p-st","name":"staging","level":1,"namespace":"shop-staging"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"id":"p-shop","name":"shop","slug":"shop","levels":[`+levels+`]},{"id":"p-blog","name":"blog","slug":"blog"}]`)
	}))
	t.Cleanup(srv.Close)
	saved, stdin := loadedCfg, os.Stdin
	t.Cleanup(func() { loadedCfg, os.Stdin = saved, stdin })
	loadedCfg = &config.Config{APIURL: srv.URL, Token: "mcli-x", OrgID: verifyTestOrg}
	list := func() string {
		return strings.Join(strings.Fields(stdoutOf(t, func() error { return projectListCmd.RunE(projectListCmd, nil) })), " ")
	}
	if said, want := list(), "ID NAME SLUG p-shop shop shop p-st shop (staging) shop-staging p-blog blog blog"; said != want {
		t.Errorf("listed %q, want %q", said, want)
	}

	// link with no argument offers it too.
	t.Chdir(t.TempDir())
	if err := os.WriteFile("answer", []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Stdin, _ = os.Open("answer")
	said := stdoutOf(t, func() error { return linkCmd.RunE(linkCmd, nil) })
	if link, err := config.LoadProjectLink(); err != nil || link.ProjectID != "p-st" || !strings.Contains(said, `"shop (staging)" (shop-staging)`) {
		t.Errorf("linked to %+v, %v, said %q", link, err, said)
	}

	levels = `{"project_id":"p-st","name":"staging","level":1}`
	if said := list(); strings.Contains(said, "p-st") {
		t.Errorf("a level with no slug was listed: %q", said)
	}
}

func TestDeletingAProjectNeverReachesALevel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method != "GET":
			t.Errorf("sent %s %s", r.Method, r.URL.Path)
		case strings.HasSuffix(r.URL.Path, "/environments"):
			_, _ = io.WriteString(w, `[{"project_id":"p-st","name":"staging","namespace":"shop-staging"}]`)
		default:
			_, _ = io.WriteString(w, `[{"id":"p-shop","name":"shop","slug":"shop"}]`)
		}
	}))
	t.Cleanup(srv.Close)
	saved := loadedCfg
	t.Cleanup(func() { loadedCfg = saved; _ = projectDeleteCmd.Flags().Set("yes", "false") })
	loadedCfg = &config.Config{APIURL: srv.URL, Token: "mcli-x", OrgID: verifyTestOrg}
	if err := projectDeleteCmd.Flags().Set("yes", "true"); err != nil {
		t.Fatal(err)
	}
	if err := projectDeleteCmd.RunE(projectDeleteCmd, []string{"shop-staging"}); err == nil {
		t.Error("a level's slug was taken for a project")
	}
}

// stdoutOf is what run prints.
func stdoutOf(t *testing.T, run func() error) string {
	t.Helper()
	return outputOf(t, &os.Stdout, run)
}

// outputOf is what run writes to file, os.Stdout or os.Stderr.
func outputOf(t *testing.T, file **os.File, run func() error) string {
	t.Helper()
	out, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := *file
	*file = w
	err = run()
	*file = saved
	w.Close()
	if err != nil {
		t.Error(err)
	}
	said, _ := io.ReadAll(out)
	return string(said)
}
