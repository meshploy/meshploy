// Package hostenv is the environment for programs the app starts on the
// person's system: a browser to open a page, the administrator prompt to
// join. Run from an AppImage, the app's own environment points GTK, GLib and
// the dynamic loader into the AppImage; a program of the system's started
// with it would load the AppImage's libraries and modules instead of its
// own. Those settings are left out, and the program starts in the person's
// home rather than inside the AppImage.
package hostenv

import (
	"os"
	"os/exec"
	"strings"
)

// bundled are the settings the AppImage's start-up scripts make.
var bundled = map[string]bool{
	"APPDIR": true, "APPIMAGE": true, "ARGV0": true, "OWD": true,
	"GTK_DATA_PREFIX": true, "GTK_THEME": true, "GDK_BACKEND": true, "GSETTINGS_SCHEMA_DIR": true,
	"GI_TYPELIB_PATH": true, "GTK_EXE_PREFIX": true, "GTK_PATH": true, "GTK_IM_MODULE_FILE": true,
	"GDK_PIXBUF_MODULE_FILE": true, "GIO_MODULE_DIR": true, "LD_LIBRARY_PATH": true, "LD_PRELOAD": true,
}

// Env is environ with the AppImage's settings taken out: every variable it
// sets, and its entries in path lists. appdir empty, environ is returned as it
// is.
func Env(environ []string, appdir string) []string {
	if appdir == "" {
		return environ
	}
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		if bundled[k] {
			continue
		}
		if strings.Contains(v, appdir) {
			var keep []string
			for _, part := range strings.Split(v, ":") {
				if part != "" && !strings.HasPrefix(part, appdir) {
					keep = append(keep, part)
				}
			}
			if len(keep) == 0 {
				continue
			}
			v = strings.Join(keep, ":")
		}
		out = append(out, k+"="+v)
	}
	return out
}

// Command is exec.Command for a program of the system's.
func Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	Prepare(cmd)
	return cmd
}

// Prepare gives cmd the system's environment, and the home folder to start
// in, when the app runs from an AppImage. On Windows it keeps a console
// program from opening a console window.
func Prepare(cmd *exec.Cmd) {
	hideConsole(cmd)
	appdir := os.Getenv("APPDIR")
	if appdir == "" || os.Getenv("APPIMAGE") == "" {
		return
	}
	cmd.Env = Env(os.Environ(), appdir)
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
}
