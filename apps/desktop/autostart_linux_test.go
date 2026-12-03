package main

import (
	"os"
	"strings"
	"testing"
)

// An AppImage starts at login from the AppImage file, not from the mount it
// runs in, and turning it off removes the entry.
func TestAutostartAppImage(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPIMAGE", "/home/a/Apps/Meshploy 0.28.AppImage")
	if autostartEnabled(nil) {
		t.Fatal("enabled before it was set")
	}
	if err := setAutostart(nil, true); err != nil {
		t.Fatal(err)
	}
	p, _ := autostartPath()
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `Exec="/home/a/Apps/Meshploy 0.28.AppImage" --hidden`) || !autostartEnabled(nil) {
		t.Fatalf("entry:\n%s", b)
	}
	if err := setAutostart(nil, false); err != nil || autostartEnabled(nil) {
		t.Fatalf("still enabled: %v", err)
	}
	if err := setAutostart(nil, false); err != nil {
		t.Fatalf("turning off twice: %v", err)
	}
}

func TestExecQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/bin/meshploy-desktop": "/usr/bin/meshploy-desktop",
		`/a b/x`:                    `"/a b/x"`,
		`/a"b $c`:                   `"/a\\"b \\$c"`,
		`/a\b c`:                    `"/a\\\\b c"`,
	} {
		if got := execQuote(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
