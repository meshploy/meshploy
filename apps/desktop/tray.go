package main

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/meshploy/apps/desktop/internal/account"
	"github.com/meshploy/apps/desktop/internal/spaces"
	"github.com/meshploy/apps/desktop/internal/update"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// trayEvery is how often the tray asks the spaces again by itself.
const trayEvery = 5 * time.Minute

// updateEvery is how often the app asks whether a newer version is out.
const updateEvery = 24 * time.Hour

// trayAsk bounds asking one space for its apps or workspaces.
const trayAsk = 15 * time.Second

// trayMenu is the tray's menu: the window, then each space with what can be
// opened there, then Quit. Building it asks every signed-in space, so it is
// built in the background and swapped in whole.
type trayMenu struct {
	app  *application.App
	tray *application.SystemTray
	svc  *App
	show func()

	kick chan struct{}

	// mu guards shares: the shares from this computer as last gathered,
	// which Quit offers to stop.
	mu     sync.Mutex
	shares []trayShare

	// newer is the released version this one is behind, asked updateEvery.
	// Only run reads and writes it, and build, which run calls.
	newer   string
	askedAt time.Time
}

// trayShare is a share from this computer, and the space it is in.
type trayShare struct {
	ref   SpaceRef
	share Share
}

func newTrayMenu(app *application.App, tray *application.SystemTray, svc *App, show func()) *trayMenu {
	t := &trayMenu{app: app, tray: tray, svc: svc, show: show, kick: make(chan struct{}, 1)}
	// Until the spaces have answered, the menu has the window and Quit.
	tray.SetMenu(t.build(nil))
	// A click opens the window; on a Mac it opens the menu, as menu bar
	// items do there.
	if runtime.GOOS != "darwin" {
		tray.OnClick(show)
	}
	return t
}

// refresh asks for the menu to be built again soon.
func (t *trayMenu) refresh() {
	select {
	case t.kick <- struct{}{}:
	default:
	}
}

// run rebuilds the menu when asked, and on its own every trayEvery.
func (t *trayMenu) run(ctx context.Context) {
	tick := time.NewTicker(trayEvery)
	defer tick.Stop()
	for {
		entries := t.gather(ctx)
		if time.Since(t.askedAt) > updateEvery {
			// Not known is not said: a computer that is offline asks again
			// the next time the menu is built.
			if v, err := update.Newer(ctx, update.Releases, version); err == nil {
				t.newer, t.askedAt = v, time.Now()
			}
		}
		menu := t.build(entries)
		application.InvokeAsync(func() { t.tray.SetMenu(menu) })
		select {
		case <-ctx.Done():
			return
		case <-t.kick:
		case <-tick.C:
		}
	}
}

// trayEntry is one space as the menu lists it.
type trayEntry struct {
	space    spaces.Space
	signedIn bool
	// links are what can be opened there: apps for an install, workspaces'
	// consoles for an account.
	links []trayLink
	// note says why there are none, when asking failed.
	note string
	// shares are the shares from this computer in the space, or in the
	// spaces an account reaches.
	shares []trayShare
}

type trayLink struct{ label, url string }

// gather asks every signed-in space at once.
func (t *trayMenu) gather(ctx context.Context) []trayEntry {
	list := t.svc.store.List()
	out := make([]trayEntry, len(list))
	var wg sync.WaitGroup
	for i, sp := range list {
		out[i] = trayEntry{space: sp, signedIn: t.svc.store.Token(sp.ID) != ""}
		if !out[i].signedIn {
			continue
		}
		wg.Add(1)
		go func(e *trayEntry) {
			defer wg.Done()
			got := make(chan trayEntry, 1)
			go func(e trayEntry) {
				e.links, e.note = t.ask(e.space)
				e.shares = t.sharesIn(e.space)
				got <- e
			}(*e)
			select {
			case r := <-got:
				*e = r
			case <-time.After(trayAsk):
				e.note = "Not answering"
			case <-ctx.Done():
			}
		}(&out[i])
	}
	wg.Wait()
	var all []trayShare
	for _, e := range out {
		all = append(all, e.shares...)
	}
	t.mu.Lock()
	t.shares = all
	t.mu.Unlock()
	return out
}

// sharesIn are the shares from this computer in a signed-in space, or in
// every space an account reaches.
func (t *trayMenu) sharesIn(sp spaces.Space) []trayShare {
	var refs []SpaceRef
	if sp.Kind == spaces.KindAccount {
		for _, w := range t.svc.CachedWorkspaces(sp.ID) {
			if w.ID != "" {
				refs = append(refs, SpaceRef{Account: sp.ID, Workspace: w.ID})
			}
		}
	} else {
		refs = []SpaceRef{{ID: sp.ID}}
	}
	var out []trayShare
	for _, ref := range refs {
		got, err := t.svc.Shares(ref)
		if err != nil {
			continue
		}
		for _, s := range got.FromHere {
			out = append(out, trayShare{ref: ref, share: s})
		}
	}
	return out
}

// ask is what can be opened in a signed-in space, or why it could not say.
func (t *trayMenu) ask(sp spaces.Space) ([]trayLink, string) {
	var links []trayLink
	if sp.Kind == spaces.KindAccount {
		ws, err := t.svc.Workspaces(sp.ID)
		if err != nil {
			return nil, "Could not ask the account"
		}
		for _, w := range ws {
			if w.ConsoleURL != "" {
				links = append(links, trayLink{workspaceLabel(w), w.ConsoleURL})
			}
		}
		return links, ""
	}
	apps, err := t.svc.Reach(sp.ID)
	if err != nil {
		return nil, "Could not reach it"
	}
	for _, a := range apps.Open {
		links = append(links, trayLink{a.Name, a.URL})
	}
	return links, ""
}

func workspaceLabel(w account.Workspace) string {
	if w.Kind == "cloud" {
		return w.Server + " · " + w.Name
	}
	return w.Name + " on " + w.Server
}

// build is the menu for entries; nil while they have not been asked yet.
func (t *trayMenu) build(entries []trayEntry) *application.Menu {
	m := t.app.NewMenu()
	m.Add("Open Meshploy").OnClick(func(*application.Context) { t.show() })
	if t.newer != "" {
		m.Add("Version " + t.newer + " is out: download it").OnClick(func(*application.Context) { openURL(update.Page) })
	}
	if len(entries) > 0 {
		m.AddSeparator()
	}
	for _, e := range entries {
		e := e
		if !e.signedIn {
			m.Add(e.space.Name + " (not signed in)").OnClick(func(*application.Context) { t.show() })
			continue
		}
		sub := m.AddSubmenu(e.space.Name)
		for _, l := range e.links {
			l := l
			sub.Add(l.label).OnClick(func(*application.Context) { openURL(l.url) })
		}
		switch {
		case e.note != "":
			sub.Add(e.note).SetEnabled(false)
		case len(e.links) == 0 && e.space.Kind == spaces.KindAccount:
			sub.Add("No workspaces yet").SetEnabled(false)
		case len(e.links) == 0:
			sub.Add("No apps yet").SetEnabled(false)
		}
		sub.AddSeparator()
		label := "Open console"
		if e.space.Kind == spaces.KindAccount {
			label = "Open your account"
		}
		console := e.space.ConsoleURL
		sub.Add(label).OnClick(func(*application.Context) { openURL(console) })
	}
	var shares []trayShare
	for _, e := range entries {
		shares = append(shares, e.shares...)
	}
	if len(shares) > 0 {
		m.AddSeparator()
		m.Add("Shared from this computer").SetEnabled(false)
		for _, sh := range shares {
			sh := sh
			sub := m.AddSubmenu(fmt.Sprintf("Port %d at %s", sh.share.Port, sh.share.Hostname))
			sub.Add("Open").OnClick(func(*application.Context) { openURL(sh.share.URL) })
			sub.Add("Copy link").OnClick(func(*application.Context) { t.app.Clipboard.SetText(sh.share.URL) })
			sub.Add("Stop sharing").OnClick(func(*application.Context) {
				go func() { _ = t.svc.StopShare(sh.ref, sh.share.ID) }()
			})
		}
	}
	m.AddSeparator()
	m.AddCheckbox("Start at login", autostartEnabled(t.app)).OnClick(func(ctx *application.Context) {
		on := ctx.ClickedMenuItem().Checked()
		if err := setAutostart(t.app, on); err != nil {
			ctx.ClickedMenuItem().SetChecked(!on)
		}
	})
	m.Add("Quit Meshploy").OnClick(func(*application.Context) { t.quit() })
	return m
}

// quit ends the app, asking first whether to stop the ports shared from this
// computer: a share left running answers nothing while the app is gone, and
// forgotten shares are how open ports pile up.
func (t *trayMenu) quit() {
	t.mu.Lock()
	shares := append([]trayShare(nil), t.shares...)
	t.mu.Unlock()
	if len(shares) == 0 {
		t.app.Quit()
		return
	}
	what := "1 port is"
	if len(shares) > 1 {
		what = fmt.Sprintf("%d ports are", len(shares))
	}
	d := t.app.Dialog.Question().SetTitle("Quit Meshploy").
		SetMessage(what + " shared from this computer. Stop sharing before quitting?")
	stop := d.AddButton("Stop sharing and quit").OnClick(func() {
		for _, sh := range shares {
			_ = t.svc.StopShare(sh.ref, sh.share.ID)
		}
		t.app.Quit()
	})
	d.AddButton("Keep sharing and quit").OnClick(func() { t.app.Quit() })
	cancel := d.AddButton("Cancel")
	d.SetDefaultButton(stop).SetCancelButton(cancel).Show()
}
