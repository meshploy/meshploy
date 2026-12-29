package handler

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// An image without bash (nginx:alpine) still gets a shell.
func TestPodShellWithoutBash(t *testing.T) {
	bin := t.TempDir()
	sh, err := exec.LookPath("dash")
	if err != nil {
		t.Skip("no dash here to play an image's sh")
	}
	if err := os.Symlink(sh, filepath.Join(bin, "sh")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(bin, "sh"), "-c", podShell)
	cmd.Env = []string{"PATH=" + bin, "HOME=" + bin}
	cmd.Stdin = strings.NewReader("echo open\n")
	// Only what it prints: a login shell reads this machine's /etc/profile, which may complain without its tools.
	if out, err := cmd.Output(); err != nil || strings.TrimSpace(string(out)) != "open" {
		t.Fatalf("got %q, %v; want a shell", out, err)
	}
}
