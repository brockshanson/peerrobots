//go:build !windows

package copilot

import (
	"os/exec"
	"syscall"
)

func setSession(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
