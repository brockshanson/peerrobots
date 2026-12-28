//go:build !windows

package doctor

import (
	"os/exec"
	"syscall"
)

func detachFromTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
