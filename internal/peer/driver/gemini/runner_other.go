//go:build !linux && !windows

package gemini

import (
	"os/exec"
	"syscall"
)

func setSpawnAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func killProcessGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }
