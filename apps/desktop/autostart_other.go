//go:build !linux

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// setAutostart starts the app at login, in the tray, or stops it doing so.
func setAutostart(app *application.App, on bool) error {
	if !on {
		return app.Autostart.Disable()
	}
	return app.Autostart.EnableWithOptions(application.AutostartOptions{
		Identifier: appID, Arguments: []string{hiddenFlag}})
}

func autostartEnabled(app *application.App) bool {
	st, err := app.Autostart.Status()
	return err == nil && st.Enabled
}
