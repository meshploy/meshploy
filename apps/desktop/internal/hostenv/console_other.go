//go:build !windows

package hostenv

import "os/exec"

func hideConsole(*exec.Cmd) {}
