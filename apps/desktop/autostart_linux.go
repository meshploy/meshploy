package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// On Linux the app writes its own login entry (XDG autostart), so that an
// AppImage starts from the AppImage file: the path it runs from inside is a
// mount made afresh each launch, which Wails' entry would name.

func autostartPath() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "autostart", appID+".desktop"), nil
}

// launcher is what starts this app again: the AppImage file when it runs from
// one, else its own binary.
func launcher() (string, error) {
	if img := os.Getenv("APPIMAGE"); img != "" {
		return img, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return exe, nil
}

func setAutostart(_ *application.App, on bool) error {
	path, err := autostartPath()
	if err != nil {
		return err
	}
	if !on {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := launcher()
	if err != nil {
		return err
	}
	if strings.ContainsAny(exe, "\n\r") {
		return errors.New("the app's path holds a line break")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	entry := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=Meshploy\nExec=%s %s\nIcon=%s\nTerminal=false\nX-GNOME-Autostart-enabled=true\n",
		execQuote(exe), hiddenFlag, appID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(entry), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func autostartEnabled(_ *application.App) bool {
	_, err := os.Stat(func() string { p, _ := autostartPath(); return p }())
	return err == nil
}

// execQuote quotes a path for a desktop entry's Exec key.
func execQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'\\$`") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", "$", `\\$`)
	return `"` + r.Replace(s) + `"`
}
