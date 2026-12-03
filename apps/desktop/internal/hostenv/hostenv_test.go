package hostenv

import (
	"slices"
	"testing"
)

func TestEnv(t *testing.T) {
	in := []string{
		"HOME=/home/a", "APPDIR=/tmp/.mount_x", "APPIMAGE=/home/a/M.AppImage",
		"GTK_PATH=/tmp/.mount_x//usr/lib/gtk-3.0", "GDK_BACKEND=x11",
		"XDG_DATA_DIRS=/tmp/.mount_x/usr/share:/usr/share:/usr/local/share",
		"PATH=/tmp/.mount_x/usr/bin:/usr/bin", "LANG=en_GB.UTF-8",
	}
	got := Env(in, "/tmp/.mount_x")
	want := []string{"HOME=/home/a", "XDG_DATA_DIRS=/usr/share:/usr/local/share", "PATH=/usr/bin", "LANG=en_GB.UTF-8"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	if out := Env(in, ""); !slices.Equal(out, in) {
		t.Fatal("changed the environment of an app not run from an AppImage")
	}
}
