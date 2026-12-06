package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Run from an AppImage the app lists itself in the launcher, points the entry
// at the file's new place after a move, and leaves an unchanged entry alone.
func TestAddToLauncher(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("APPIMAGE", "")
	if changed, _ := addToLauncher(); changed {
		t.Fatal("listed itself without an AppImage")
	}

	t.Setenv("APPIMAGE", "/home/a/Applications/meshploy-desktop-0.28.0-x86_64.AppImage")
	if changed, err := addToLauncher(); !changed || err != nil {
		t.Fatalf("first run: %v %v", changed, err)
	}
	entry := filepath.Join(data, "applications", appID+".desktop")
	b, _ := os.ReadFile(entry)
	if !strings.Contains(string(b), "Exec=/home/a/Applications/meshploy-desktop-0.28.0-x86_64.AppImage\n") || !strings.Contains(string(b), "Icon="+appID) {
		t.Fatalf("entry:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(data, "icons", "hicolor", "256x256", "apps", appID+".png")); err != nil {
		t.Fatal("no icon")
	}
	if changed, _ := addToLauncher(); changed {
		t.Fatal("rewrote an entry that was right")
	}

	t.Setenv("APPIMAGE", "/home/a/My Apps/Meshploy.AppImage")
	if changed, _ := addToLauncher(); !changed {
		t.Fatal("did not follow the move")
	}
	b, _ = os.ReadFile(entry)
	if !strings.Contains(string(b), `Exec="/home/a/My Apps/Meshploy.AppImage"`) {
		t.Fatalf("entry after the move:\n%s", b)
	}
}
