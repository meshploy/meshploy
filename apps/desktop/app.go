package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/meshploy/apps/desktop/internal/account"
	"github.com/meshploy/apps/desktop/internal/discover"
	"github.com/meshploy/apps/desktop/internal/hostenv"
	"github.com/meshploy/apps/desktop/internal/join"
	"github.com/meshploy/apps/desktop/internal/meshstate"
	"github.com/meshploy/apps/desktop/internal/signin"
	"github.com/meshploy/apps/desktop/internal/spaces"
	"github.com/meshploy/apps/desktop/internal/trust"
	"github.com/meshploy/packages/client"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// App is what the window calls. Every method is safe to call from the
// window's thread; long work runs in the background and reports by event.
type App struct {
	ctx   context.Context
	store *spaces.Store

	mu      sync.Mutex
	signins map[string]context.CancelFunc
	// renewing lets one renewal of an account's sign-in run at a time: a
	// refresh token used twice makes the account plane revoke the app.
	renewing sync.Mutex
	hostname string
	// tray is the tray's menu, rebuilt when the list or a sign-in changes.
	tray *trayMenu
}

func NewApp(store *spaces.Store) *App {
	host, _ := os.Hostname()
	return &App{store: store, signins: map[string]context.CancelFunc{}, hostname: host}
}

// ServiceStartup runs as the app starts, before the window loads.
func (a *App) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	a.ctx = ctx
	if a.tray != nil {
		go a.tray.run(ctx)
	}
	return nil
}

// changed tells the tray the list or a sign-in changed.
func (a *App) changed() {
	if a.tray != nil {
		a.tray.refresh()
	}
}

// signInEnded tells the window and the tray a sign-in ended: err is empty
// when it worked.
func (a *App) signInEnded(id, err string) { a.signInEndedAs(id, id, err) }

// signInEndedAs is signInEnded for a sign-in whose space is now final: an
// account found to be one already listed.
func (a *App) signInEndedAs(id, final, err string) {
	application.Get().Event.Emit("signin", map[string]string{"id": id, "space": final, "error": err})
	a.changed()
}

// openURL opens a page in the person's browser. From an AppImage the browser
// is started with the system's environment, not the AppImage's.
// openURL opens a web page in the person's browser. Only http and https:
// many addresses come from a server, and another scheme would hand them to
// whatever program the system keeps for it.
func openURL(u string) {
	if !webURL(u) {
		return
	}
	if runtime.GOOS == "linux" && os.Getenv("APPIMAGE") != "" {
		cmd := hostenv.Command("xdg-open", u)
		if err := cmd.Start(); err == nil {
			go cmd.Wait()
			return
		}
	}
	_ = application.Get().Browser.OpenURL(u)
}

// SpaceView is a space as the window shows it.
type SpaceView struct {
	spaces.Space
	SignedIn bool `json:"signed_in"`
	// Local is a space whose certificates come from its own authority.
	Local bool `json:"local"`
}

func (a *App) view(sp spaces.Space) SpaceView {
	return SpaceView{Space: sp, SignedIn: a.store.Token(sp.ID) != "", Local: sp.CAPEM != ""}
}

// Spaces is the list.
func (a *App) Spaces() []SpaceView {
	list := a.store.List()
	out := make([]SpaceView, len(list))
	for i, sp := range list {
		out[i] = a.view(sp)
	}
	return out
}

// Discover listens on this network for a few seconds and returns the local
// installs heard there that are not in the list yet.
func (a *App) Discover() ([]discover.Found, error) {
	found, err := discover.Browse(a.ctx, 3*time.Second)
	if err != nil {
		return nil, fmt.Errorf("listen on this network: %w", err)
	}
	have := map[string]bool{}
	for _, sp := range a.store.List() {
		have[sp.APIURL] = true
	}
	out := found[:0]
	for _, f := range found {
		if !have[f.APIURL] {
			out = append(out, f)
		}
	}
	return out, nil
}

// AddFound keeps an install heard on the network, trusting its own authority
// for it once the authority matches the fingerprint it announced.
// FoundCheck is a found install's certificate authority, for the person to
// compare with the one the install itself shows before the app trusts it.
type FoundCheck struct {
	Fingerprint string `json:"fingerprint"`
}

// errUnconfirmed is a space whose authority the person has not compared yet.
var errUnconfirmed = errors.New("compare this space's certificate fingerprint with the one its installer printed, or its console shows, first")

// CheckFound fetches a found install's authority and returns its fingerprint
// for the person to compare. Nothing is kept: the network announcement it
// matched proves nothing, as anyone on the network can send one.
func (a *App) CheckFound(f discover.Found) (FoundCheck, error) {
	if f.CAFingerprint == "" {
		return FoundCheck{}, errors.New("this install announced no certificate authority to check")
	}
	pem, err := trust.Fetch(a.ctx, f.ConsoleURL, f.CAFingerprint)
	if err != nil {
		return FoundCheck{}, err
	}
	fp, err := trust.FingerprintPEM(pem)
	return FoundCheck{Fingerprint: fp}, err
}

// AddFound keeps a found install once the person has confirmed its
// authority's fingerprint, confirmed being the one they compared.
func (a *App) AddFound(f discover.Found, confirmed string) (SpaceView, error) {
	defer a.changed()
	fp, err := trust.ParseFingerprint(confirmed)
	if err != nil {
		return SpaceView{}, errUnconfirmed
	}
	pem, err := trust.Fetch(a.ctx, f.ConsoleURL, fp)
	if err != nil {
		return SpaceView{}, err
	}
	name := strings.TrimPrefix(f.Name, "Meshploy on ")
	sp := spaces.Space{Name: name, Kind: spaces.KindFound, ConsoleURL: f.ConsoleURL, APIURL: f.APIURL,
		HeadscaleURL: f.HeadscaleURL, CAPEM: pem, CAFingerprint: fp, CAConfirmed: true}
	c, err := a.store.Client(sp)
	if err != nil {
		return SpaceView{}, err
	}
	if info, err := c.LoginInfo(); err == nil {
		sp.Version = info.Version
	}
	sp, err = a.store.Add(sp)
	return a.view(sp), err
}

// errNeedsFingerprint is a typed address whose certificate this computer
// does not trust: a local install, kept only with the fingerprint its
// installer printed. The window asks for it when an error starts with this.
var errNeedsFingerprint = errors.New("needs-fingerprint: this install signs its own certificates")

// AddByAddress keeps an install a person typed the address of, once it
// answers as Meshploy. A certificate this computer does not trust is a local
// install's own: with fingerprint, the one its installer printed or its
// domain's page shows, its authority is fetched, checked against it and
// trusted for this space alone, as one found on the network is.
func (a *App) AddByAddress(typed, fingerprint string) (SpaceView, error) {
	defer a.changed()
	base, err := spaces.Normalize(typed)
	if err != nil {
		return SpaceView{}, err
	}
	c := client.New(base, "")
	var caPEM, fp string
	if strings.TrimSpace(fingerprint) != "" {
		if fp, err = trust.ParseFingerprint(fingerprint); err != nil {
			return SpaceView{}, err
		}
		if caPEM, err = trust.Fetch(a.ctx, base, fp); err != nil {
			return SpaceView{}, err
		}
		rt, err := spaces.Transport(caPEM)
		if err != nil {
			return SpaceView{}, err
		}
		c.SetTransport(rt)
	}
	info, err := c.LoginInfo()
	// The domain alone is what people remember: its console is at a name under it.
	if console := spaces.ConsoleOf(base); err != nil && caPEM == "" && console != "" {
		cc := client.New(console, "")
		if i, cerr := cc.LoginInfo(); cerr == nil {
			base, c, info, err = console, cc, i, nil
		}
	}
	if err != nil {
		var unknown x509.UnknownAuthorityError
		if caPEM == "" && errors.As(err, &unknown) {
			return SpaceView{}, errNeedsFingerprint
		}
		return SpaceView{}, fmt.Errorf("%s does not answer as a Meshploy install: %w", base, err)
	}
	api := strings.TrimRight(info.APIURL, "/")
	if api == "" {
		api = base
	}
	console := strings.TrimRight(info.ConsoleURL, "/")
	if console == "" {
		console = base
	}
	sp := spaces.Space{Name: hostOf(console), Kind: spaces.KindAddress,
		ConsoleURL: console, APIURL: api, HeadscaleURL: strings.TrimRight(info.HeadscaleURL, "/"), Version: info.Version}
	if caPEM != "" {
		sp.Kind, sp.CAPEM, sp.CAFingerprint, sp.CAConfirmed = spaces.KindFound, caPEM, fp, true
	}
	sp, err = a.store.Add(sp)
	return a.view(sp), err
}

// Remove forgets a space, and stops a sign-in waiting for it.
func (a *App) Remove(id string) error {
	defer a.changed()
	a.cancelSignIn(id)
	return a.store.Remove(id)
}

// SignInStarted is what the person checks in the browser.
type SignInStarted struct {
	// UserCode is empty for an account, whose page names the app instead.
	UserCode        string `json:"user_code"`
	VerificationURL string `json:"verification_url"`
	SpaceID         string `json:"space_id"`
}

// SignIn starts a sign-in, opens the browser to approve it, and waits in the
// background; the window hears "signin" with the space's ID and an error, if
// any, when it ends.
func (a *App) SignIn(id string) (SignInStarted, error) {
	sp, err := a.store.Get(id)
	if err != nil {
		return SignInStarted{}, err
	}
	if sp.Kind == spaces.KindAccount {
		return a.signInAccount(sp)
	}
	if sp.Unconfirmed() {
		return SignInStarted{}, errUnconfirmed
	}
	c, err := a.store.Client(sp)
	if err != nil {
		return SignInStarted{}, err
	}
	login, err := signin.Start(c, "Meshploy app on "+a.hostname)
	if err != nil {
		return SignInStarted{}, fmt.Errorf("start the sign-in: %w", err)
	}
	if !webURL(login.VerificationURL) {
		return SignInStarted{}, errNotWebPage
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancelSignIn(id)
	a.mu.Lock()
	a.signins[id] = cancel
	a.mu.Unlock()
	openURL(login.VerificationURL)
	go func() {
		defer a.cancelSignIn(id)
		msg := ""
		token, err := signin.Wait(ctx, c, login)
		if err == nil {
			err = a.finishSignIn(sp, token)
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			msg = err.Error()
		}
		a.signInEnded(id, msg)
	}()
	return SignInStarted{UserCode: login.UserCode, VerificationURL: login.VerificationURL, SpaceID: id}, nil
}

func (a *App) finishSignIn(sp spaces.Space, token string) error {
	c := client.New(sp.APIURL, token)
	rt, err := spaces.Transport(sp.CAPEM)
	if err != nil {
		return err
	}
	if rt != nil {
		c.SetTransport(rt)
	}
	orgs, err := c.ListOrgs()
	if err != nil || len(orgs) == 0 {
		return fmt.Errorf("signed in, but its organisation could not be read: %v", err)
	}
	return a.store.SignedIn(sp.ID, token, orgs[0].ID)
}

func (a *App) cancelSignIn(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cancel, ok := a.signins[id]; ok {
		cancel()
		delete(a.signins, id)
	}
}

// ConnectAccount adds a Meshploy account (Meshploy Cloud when base is empty)
// and starts signing in to it; the window hears "signin" when it ends.
func (a *App) ConnectAccount(base string) (SignInStarted, error) {
	if strings.TrimSpace(base) == "" {
		base = account.DefaultURL
	}
	base, err := spaces.Normalize(base)
	if err != nil {
		return SignInStarted{}, err
	}
	name := "Meshploy Cloud"
	if base != account.DefaultURL {
		name = hostOf(base)
	}
	sp, err := a.store.Add(spaces.Space{Name: name, Kind: spaces.KindAccount, ConsoleURL: base, APIURL: base})
	if err != nil {
		return SignInStarted{}, err
	}
	return a.signInAccount(sp)
}

// signInAccount opens the account's approval page and waits for it in the
// background.
func (a *App) signInAccount(sp spaces.Space) (SignInStarted, error) {
	ap, err := account.Begin(a.ctx, sp.APIURL, "Meshploy app on "+a.hostname,
		account.Client{ID: sp.OAuthClientID, Redirect: sp.OAuthRedirect})
	if err != nil {
		return SignInStarted{}, err
	}
	if !webURL(ap.URL) {
		return SignInStarted{}, errNotWebPage
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancelSignIn(sp.ID)
	a.mu.Lock()
	a.signins[sp.ID] = cancel
	a.mu.Unlock()
	// The client is kept now, so a sign-in abandoned here still reuses it.
	_ = a.store.SignedInAccount(sp.ID, a.store.Token(sp.ID), a.store.RefreshToken(sp.ID), ap.Client.ID, ap.Client.Redirect)
	openURL(ap.URL)
	go func() {
		defer a.cancelSignIn(sp.ID)
		msg := ""
		final := sp.ID
		t, err := ap.Finish(ctx)
		if err == nil {
			err = a.store.SignedInAccount(sp.ID, t.Access, t.Refresh, ap.Client.ID, ap.Client.Redirect)
		}
		if err == nil {
			_ = a.store.SetAccessExpiry(sp.ID, t.Expires)
		}
		if err == nil {
			// Who signed in tells this account from others on the same
			// plane, and the same account signed in twice from a new one.
			if me, werr := account.WhoAmI(a.ctx, sp.APIURL, t.Access); werr == nil {
				final, err = a.store.Adopt(sp.ID, me.ID, me.Email)
			}
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			msg = err.Error()
		}
		a.signInEndedAs(sp.ID, final, msg)
	}()
	return SignInStarted{VerificationURL: ap.URL, SpaceID: sp.ID}, nil
}

// Workspaces lists the spaces an account reaches, and keeps the answer to
// show at once the next time the app starts.
func (a *App) Workspaces(id string) ([]account.Workspace, error) {
	var ws []account.Workspace
	err := a.withAccount(id, func(sp spaces.Space, access string) error {
		var err error
		ws, err = account.Workspaces(a.ctx, sp.APIURL, access)
		if err == nil && sp.AccountID == "" {
			// Signed in before the account plane said who it is: ask now,
			// without holding up the list.
			go func() {
				if me, werr := account.WhoAmI(a.ctx, sp.APIURL, access); werr == nil {
					if _, aerr := a.store.Adopt(sp.ID, me.ID, me.Email); aerr == nil {
						a.changed()
					}
				}
			}()
		}
		return err
	})
	if err == nil {
		_ = a.store.Remember("workspaces:"+id, ws)
	}
	return ws, err
}

// CachedWorkspaces is what Workspaces last answered for an account, shown
// while it is asked again; empty when it never answered.
func (a *App) CachedWorkspaces(id string) []account.Workspace {
	var ws []account.Workspace
	if !a.store.Recall("workspaces:"+id, &ws) {
		return []account.Workspace{}
	}
	return ws
}

// renewAhead is how long before its access token runs out an account's
// sign-in is renewed.
const renewAhead = 2 * time.Minute

// withAccount runs fn with an account space's access: renewed first when it
// is about to run out, and once more if the account refuses it anyway. An
// account whose sign-in ended is signed out here.
func (a *App) withAccount(id string, fn func(sp spaces.Space, access string) error) error {
	sp, err := a.store.Get(id)
	if err != nil {
		return err
	}
	if sp.Kind != spaces.KindAccount {
		return errors.New("this is not an account")
	}
	access := a.store.Token(id)
	if access == "" {
		return errors.New("sign in to this account first")
	}
	if exp := a.store.AccessExpiry(id); !exp.IsZero() && time.Until(exp) < renewAhead {
		if access, err = a.renew(sp, access); err != nil {
			return err
		}
	}
	err = fn(sp, access)
	if !errors.Is(err, account.ErrSignedOut) {
		return err
	}
	if access, err = a.renew(sp, access); err != nil {
		return err
	}
	return fn(sp, access)
}

// renew trades an account's refresh token for new tokens, one renewal at a
// time: a caller that waited finds the access already renewed and uses it.
func (a *App) renew(sp spaces.Space, stale string) (string, error) {
	a.renewing.Lock()
	defer a.renewing.Unlock()
	if cur := a.store.Token(sp.ID); cur != "" && cur != stale {
		return cur, nil
	}
	t, err := account.Refresh(a.ctx, sp.APIURL, account.Client{ID: sp.OAuthClientID, Redirect: sp.OAuthRedirect}, a.store.RefreshToken(sp.ID))
	if err != nil {
		if errors.Is(err, account.ErrSignedOut) {
			_ = a.store.SignedInAccount(sp.ID, "", "", "", "")
			a.changed()
		}
		return "", err
	}
	if err := a.store.SignedInAccount(sp.ID, t.Access, t.Refresh, "", ""); err != nil {
		return "", err
	}
	_ = a.store.SetAccessExpiry(sp.ID, t.Expires)
	return t.Access, nil
}

// call is one tool of a space an account reaches, as that account.
func (a *App) call(accountID, workspace, tool string, args map[string]any, into any) error {
	args["workspace"] = workspace
	return a.withAccount(accountID, func(sp spaces.Space, access string) error {
		text, err := account.CallTool(a.ctx, sp.APIURL, access, tool, args)
		if err != nil {
			return err
		}
		if into == nil {
			return nil
		}
		if err := json.Unmarshal([]byte(text), into); err != nil {
			return fmt.Errorf("%s: %s", tool, strings.TrimSpace(text))
		}
		return nil
	})
}

// SpaceApps is Reach for a space an account reaches.
func (a *App) SpaceApps(accountID, workspace string) (Apps, error) {
	var projects []struct{ ID, Name string }
	if err := a.call(accountID, workspace, "list_resources", map[string]any{"type": "projects"}, &projects); err != nil {
		return Apps{}, err
	}
	var routes []routeInfo
	for _, p := range projects {
		var rs []struct {
			ID              string `json:"id"`
			Hostname        string `json:"hostname"`
			ServiceID       string `json:"service_id"`
			Published       bool   `json:"published"`
			Zone            string `json:"zone"`
			Target          string `json:"target"`
			RedirectRouteID string `json:"redirect_route_id"`
			ShareOwnerID    string `json:"share_owner_id"`
		}
		if err := a.call(accountID, workspace, "list_resources", map[string]any{"type": "routes", "project_id": p.ID}, &rs); err != nil || len(rs) == 0 {
			continue
		}
		names := map[string]string{}
		var svcs []struct{ ID, Name string }
		if err := a.call(accountID, workspace, "list_resources", map[string]any{"type": "services", "project_id": p.ID}, &svcs); err == nil {
			for _, s := range svcs {
				names[s.ID] = s.Name
			}
		}
		for _, r := range rs {
			routes = append(routes, routeInfo{ID: r.ID, Hostname: r.Hostname, ProjectID: p.ID, Project: p.Name,
				ServiceID: r.ServiceID, ServiceName: names[r.ServiceID], Internal: r.Zone == "internal", Published: r.Published,
				Redirect: r.RedirectRouteID != "" || strings.HasPrefix(r.Target, "redirect"), RedirectTo: r.RedirectRouteID,
				Share: r.ShareOwnerID != ""})
		}
	}
	return groupApps(routes), nil
}

// reached is a space an account reaches, as the join needs it: its API and
// control server, which it says itself at login-info.
func (a *App) reached(accountID, workspace string) (spaces.Space, error) {
	ws, err := a.Workspaces(accountID)
	if err != nil {
		return spaces.Space{}, err
	}
	for _, w := range ws {
		if w.ID != workspace {
			continue
		}
		if w.ConsoleURL == "" {
			return spaces.Space{}, errors.New("this space has no address to join through")
		}
		info, err := client.New(w.ConsoleURL, "").LoginInfo()
		if err != nil {
			return spaces.Space{}, fmt.Errorf("%s does not answer: %w", w.ConsoleURL, err)
		}
		api := strings.TrimRight(info.APIURL, "/")
		if api == "" {
			api = w.ConsoleURL
		}
		return spaces.Space{Name: w.Name, ConsoleURL: w.ConsoleURL, APIURL: api,
			HeadscaleURL: strings.TrimRight(info.HeadscaleURL, "/")}, nil
	}
	return spaces.Space{}, errors.New("the account no longer reaches this space")
}

// CheckJoinVia is CheckJoin for a space an account reaches.
func (a *App) CheckJoinVia(accountID, workspace string) (JoinCheck, error) {
	sp, err := a.reached(accountID, workspace)
	if err != nil {
		return JoinCheck{}, err
	}
	return a.checkJoin(sp.HeadscaleURL), nil
}

// JoinVia is Join for a space an account reaches: the account asks the space
// for a token to join with as a mesh-only machine.
func (a *App) JoinVia(accountID, workspace string) (string, error) {
	sp, err := a.reached(accountID, workspace)
	if err != nil {
		return "", err
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := a.call(accountID, workspace, "create_provisioning_token",
		map[string]any{"label": a.hostname, "role": "mesh"}, &tok); err != nil || tok.Token == "" {
		return "", fmt.Errorf("get a token to join with: %v", err)
	}
	out, err := join.Run(a.ctx, join.Plan{OS: runtime.GOOS, APIURL: sp.APIURL, Token: tok.Token})
	a.changed()
	return out, err
}

// AccountSpaces lists an account's spaces on shared servers.
func (a *App) AccountSpaces(id string) ([]account.Space, error) {
	var out []account.Space
	err := a.withAccount(id, func(sp spaces.Space, access string) error {
		var err error
		out, err = account.Spaces(a.ctx, sp.APIURL, access)
		return err
	})
	return out, err
}

// spaceControlKey is where the control server a space on shared servers last
// gave its join is kept: the account does not say it before a join.
func spaceControlKey(accountID, space string) string {
	return "space-control:" + accountID + "/" + space
}

// CheckJoinSpace is CheckJoin for an account's space on shared servers.
func (a *App) CheckJoinSpace(accountID, space string) (JoinCheck, error) {
	var control string
	a.store.Recall(spaceControlKey(accountID, space), &control)
	return a.checkJoin(control), nil
}

// JoinSpace is Join for an account's space on shared servers: the account
// asks the space's servers for a token that joins this computer as the
// person's, on the network only.
func (a *App) JoinSpace(accountID, space string) (string, error) {
	var j account.Join
	err := a.withAccount(accountID, func(sp spaces.Space, access string) error {
		var err error
		j, err = account.JoinSpace(a.ctx, sp.APIURL, access, space, a.hostname)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("get a token to join with: %w", err)
	}
	_ = a.store.Remember(spaceControlKey(accountID, space), strings.TrimRight(j.HeadscaleURL, "/"))
	out, err := join.Run(a.ctx, join.Plan{OS: runtime.GOOS, APIURL: strings.TrimRight(j.APIURL, "/"),
		HeadscaleURL: strings.TrimRight(j.HeadscaleURL, "/"), Token: j.Token})
	a.changed()
	return out, err
}

// SignOut ends this app's sign-in to a space, on the install as well. An
// account's sign-in is forgotten here; the account's own page lists the app
// until it is disconnected there.
func (a *App) SignOut(id string) error {
	defer a.changed()
	sp, err := a.store.Get(id)
	if err != nil {
		return err
	}
	if sp.Kind == spaces.KindAccount {
		a.cancelSignIn(id)
		return a.store.SignedInAccount(id, "", "", "", "")
	}
	if c, err := a.store.Client(sp); err == nil && a.store.Token(id) != "" {
		_ = c.LogoutCLI()
	}
	return a.store.SignedIn(id, "", "")
}

// Reach lists the apps the signed-in person can open in a space: every route
// of every project they can see, grouped by the service it leads to.
func (a *App) Reach(id string) (Apps, error) {
	sp, c, err := a.signedClient(id)
	if err != nil {
		return Apps{}, err
	}
	projects, err := c.ListProjects(sp.OrgID)
	if err != nil {
		return Apps{}, err
	}
	var routes []routeInfo
	for _, p := range projects {
		rs, err := c.ListRoutes(sp.OrgID, p.ID)
		if err != nil || len(rs) == 0 {
			continue
		}
		names := map[string]string{}
		if svcs, err := c.ListServices(sp.OrgID, p.ID); err == nil {
			for _, s := range svcs {
				names[s.ID] = s.Name
			}
		}
		for _, r := range rs {
			ri := routeInfo{ID: r.ID, Hostname: r.Hostname, ProjectID: p.ID, Project: p.Name,
				Internal: r.Zone == "internal", Published: r.Published, Share: r.ShareOwnerID != nil}
			if t := r.Main(); t != nil && t.ServiceID != nil {
				ri.ServiceID, ri.ServiceName = *t.ServiceID, names[*t.ServiceID]
			}
			if t := r.Main(); t != nil && t.RedirectRouteID != nil {
				ri.Redirect, ri.RedirectTo = true, *t.RedirectRouteID
			}
			routes = append(routes, ri)
		}
	}
	return groupApps(routes), nil
}

// JoinCheck is what joining a space would change on this computer, for the
// window to say before it asks for administrator rights.
type JoinCheck struct {
	// Here is a computer already on the space's network.
	Here bool `json:"here"`
	// Leaves names the network a join takes this computer off, if any.
	Leaves string `json:"leaves,omitempty"`
	// Keeps names the computer's own Tailscale network, which a join leaves
	// connected (Linux, where a space's mesh runs beside it).
	Keeps string `json:"keeps,omitempty"`
}

// CheckJoin reads which network this computer is on and compares it with the
// space's.
func (a *App) CheckJoin(id string) (JoinCheck, error) {
	sp, err := a.store.Get(id)
	if err != nil {
		return JoinCheck{}, err
	}
	control := sp.HeadscaleURL
	if control == "" {
		// An install added before it said its control server: ask it now.
		if c, err := a.store.Client(sp); err == nil {
			if info, err := c.LoginInfo(); err == nil && info.HeadscaleURL != "" {
				control = strings.TrimRight(info.HeadscaleURL, "/")
				sp.HeadscaleURL = control
				_, _ = a.store.Add(sp)
			}
		}
	}
	return a.checkJoin(control), nil
}

// checkJoin compares this computer's network with a space's control server.
func (a *App) checkJoin(control string) JoinCheck {
	st := meshstate.Read(a.ctx, runtime.GOOS)
	var out JoinCheck
	if st.Mesh.Connected {
		if meshstate.Same(st.Mesh.ControlURL, control) {
			out.Here = true
		} else {
			out.Leaves = a.networkName(st.Mesh)
		}
	}
	if st.Separate && st.System.Connected {
		out.Keeps = a.networkName(st.System)
	}
	return out
}

// networkName is how the window names a network: a space it knows by its
// name, Tailscale's own service as the person's Tailscale network.
func (a *App) networkName(n meshstate.Network) string {
	if n.IsTailscale() {
		if n.Tailnet != "" {
			return "your Tailscale network (" + n.Tailnet + ")"
		}
		return "your Tailscale network"
	}
	for _, sp := range a.store.List() {
		if meshstate.Same(sp.HeadscaleURL, n.ControlURL) {
			return sp.Name + "'s network"
		}
	}
	if h := meshstate.Host(n.ControlURL); h != "" {
		return "the network at " + h
	}
	return "another network"
}

// Join puts this computer on the space's mesh as a mesh-only node, asking
// for administrator rights the system's own way.
func (a *App) Join(id string) (string, error) {
	sp, c, err := a.signedClient(id)
	if err != nil {
		return "", err
	}
	tok, err := c.CreateProvisioningTokenFor(sp.OrgID, a.hostname, "mesh")
	if err != nil {
		return "", fmt.Errorf("get a token to join with: %w", err)
	}
	return join.Run(a.ctx, join.Plan{OS: runtime.GOOS, APIURL: sp.APIURL, HeadscaleURL: sp.HeadscaleURL, Token: tok.Token, CAPEM: sp.CAPEM})
}

// ConfirmAuthority records that the person compared a space's authority with
// the install's own; fingerprint is the one the window showed them.
func (a *App) ConfirmAuthority(id, fingerprint string) error {
	defer a.changed()
	return a.store.ConfirmCA(id, fingerprint)
}

// Open opens a page in the person's browser.
func (a *App) Open(url string) { openURL(url) }

// errNotWebPage is a sign-in whose approval page is not a web page.
var errNotWebPage = errors.New("the sign-in's approval page is not a web address")

// webURL is an absolute http or https address with a host.
func webURL(raw string) bool {
	u, err := neturl.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func (a *App) signedClient(id string) (spaces.Space, *client.Client, error) {
	sp, err := a.store.Get(id)
	if err != nil {
		return sp, nil, err
	}
	if sp.Unconfirmed() {
		return sp, nil, errUnconfirmed
	}
	if a.store.Token(id) == "" || sp.OrgID == "" {
		return sp, nil, errors.New("sign in to this space first")
	}
	c, err := a.store.Client(sp)
	return sp, c, err
}

func hostOf(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	if i := strings.IndexAny(u, "/:"); i >= 0 {
		u = u[:i]
	}
	return u
}
