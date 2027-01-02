// The Meshploy desktop app: the spaces this computer uses, local installs
// found on its network among them, signing in to each, the apps a person can
// open there, and joining this computer to a space's mesh.
//
// It lives in the system tray. Closing the window hides it; the tray's menu,
// or launching the app again, brings it back, and Quit in the menu ends it.
package main

import (
	"embed"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/meshploy/apps/desktop/internal/spaces"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/tray.png
var trayIcon []byte

//go:embed build/tray-template.png
var trayTemplate []byte

// version is this build's, set by the packaging scripts; empty in a build made
// by hand.
var version string

// appID is the app's id on every system: its desktop entry and icon on
// Linux, its single-instance name everywhere.
const appID = "com.meshploy.desktop"

// hiddenFlag starts the app in the tray with no window: how it starts at
// login.
const hiddenFlag = "--hidden"

// autostartChosen marks, in the config folder, that starting at login was set
// once; from then on it is what the person left it as.
const autostartChosen = "autostart-chosen"

func main() {
	dir, err := spaces.DefaultDir()
	if err != nil {
		log.Fatal(err)
	}
	store, err := spaces.Open(dir)
	if err != nil {
		log.Fatal(err)
	}
	svc := NewApp(store)

	var window *application.WebviewWindow
	// Launching the app again shows the one already running.
	single := &application.SingleInstanceOptions{
		UniqueID: appID,
		OnSecondInstanceLaunch: func(application.SecondInstanceData) {
			if window != nil {
				showWindow(window)
			}
		},
	}
	if !sessionBus() {
		// On Linux the lock is a name on the session bus; without one Wails
		// ends the app at start, silently. Run anyway, unlocked.
		fmt.Fprintln(os.Stderr, "meshploy-desktop: no D-Bus session bus, so a second launch starts a second app")
		single = nil
	}
	app := application.New(application.Options{
		Name:           "Meshploy",
		Description:    "The Meshploy spaces this computer uses",
		Services:       []application.Service{application.NewService(svc)},
		Assets:         application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		SingleInstance: single,
		// One id on Linux for the window, the menu entry and the icons, so
		// docks and task switchers match the running app to its entry.
		Linux: application.LinuxOptions{ApplicationID: appID},
		Mac: application.MacOptions{
			// A tray app: no Dock icon while the window is closed.
			ActivationPolicy: application.ActivationPolicyAccessory,
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
	})

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Meshploy",
		Width:            980,
		Height:           700,
		MinWidth:         720,
		MinHeight:        520,
		URL:              "/",
		BackgroundColour: application.NewRGB(14, 20, 17),
		// The app is dark whatever the system's theme, its title bar too.
		Windows: application.WindowsWindow{Theme: application.Dark},
		Hidden:  slices.Contains(os.Args[1:], hiddenFlag),
	})
	// Closing hides the window; the app keeps running in the tray.
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		window.Hide()
		e.Cancel()
	})

	tray := app.SystemTray.New()
	tray.SetTooltip("Meshploy")
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(trayTemplate)
	} else {
		tray.SetIcon(trayIcon)
		// The name trays on Linux show for it; on a Mac a label would sit
		// beside the icon in the menu bar.
		tray.SetLabel("Meshploy")
	}
	svc.tray = newTrayMenu(app, tray, svc, func() { showWindow(window) })

	// A tray app starts at login unless the person turns it off: set once,
	// the first time the app runs.
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		// An AppImage lists itself in the app launcher, and keeps the entry
		// pointing at wherever the file now is.
		if _, err := addToLauncher(); err != nil {
			log.Printf("app launcher entry: %v", err)
		}
		marker := filepath.Join(dir, autostartChosen)
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if err := setAutostart(app, true); err != nil {
			log.Printf("start at login: %v", err)
			return
		}
		_ = os.WriteFile(marker, nil, 0o600)
		svc.changed()
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// sessionBus is whether the desktop's session bus can be reached: always so
// off Linux, where nothing needs one.
func sessionBus() bool {
	if runtime.GOOS != "linux" || os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return true
	}
	_, err := os.Stat(fmt.Sprintf("/run/user/%d/bus", os.Getuid()))
	return err == nil
}

func showWindow(w *application.WebviewWindow) {
	w.Show()
	w.Restore()
	w.Focus()
}
