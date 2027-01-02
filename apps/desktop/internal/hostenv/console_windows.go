package hostenv

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// hideConsole: the app has no console, so Windows would open one, on screen,
// for each console program it starts.
func hideConsole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}
