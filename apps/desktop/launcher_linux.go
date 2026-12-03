package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// An AppImage is a single file, which no app launcher lists by itself. Run
// from one, the app adds its own entry and icon to the person's launcher
// (~/.local/share), and points the entry at wherever the AppImage is now, so
// moving the file and running it again repairs the entry. Installed from the
// .deb or .rpm it does nothing: the package has its entry already.

//go:embed build/linux/icons/meshploy-desktop-256.png
var launcherIcon []byte

//go:embed frontend/public/favicon.svg
var launcherIconSVG []byte

// systemEntry is the entry the .deb and .rpm install.
const systemEntry = "/usr/share/applications/" + appID + ".desktop"

func dataHome() (string, error) {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share"), nil
}

// addToLauncher writes or repairs the launcher entry for an AppImage. It
// reports whether it changed anything.
func addToLauncher() (bool, error) {
	img := os.Getenv("APPIMAGE")
	if img == "" {
		return false, nil
	}
	if _, err := os.Stat(systemEntry); err == nil {
		return false, nil
	}
	if strings.ContainsAny(img, "\n\r") {
		return false, fmt.Errorf("the AppImage's path holds a line break")
	}
	data, err := dataHome()
	if err != nil {
		return false, err
	}
	entryPath := filepath.Join(data, "applications", appID+".desktop")
	entry := launcherEntry(img)
	if have, err := os.ReadFile(entryPath); err == nil && string(have) == entry {
		return false, nil
	}
	icons := map[string][]byte{
		filepath.Join(data, "icons", "hicolor", "256x256", "apps", appID+".png"):  launcherIcon,
		filepath.Join(data, "icons", "hicolor", "scalable", "apps", appID+".svg"): launcherIconSVG,
	}
	for p, b := range icons {
		if err := writeFile(p, b, 0o644); err != nil {
			return false, err
		}
	}
	return true, writeFile(entryPath, []byte(entry), 0o644)
}

func launcherEntry(img string) string {
	return "[Desktop Entry]\nType=Application\nName=Meshploy\nGenericName=Meshploy spaces\n" +
		"Comment=Find Meshploy on your network, sign in, and open your apps\n" +
		"Exec=" + execQuote(img) + "\nTryExec=" + img + "\nIcon=" + appID + "\nTerminal=false\n" +
		"Categories=Network;Utility;\nKeywords=meshploy;mesh;deploy;apps;\nStartupNotify=true\n" +
		"StartupWMClass=" + appID + "\nX-AppImage-Integrated=true\n"
}

func writeFile(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
