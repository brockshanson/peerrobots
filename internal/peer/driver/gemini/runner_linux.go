//go:build linux

package gemini

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// Setsid alone: Go's setpgid after setsid fails EPERM on a session leader.
func setSpawnAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// What it cannot reach: a descendant that called setsid(2) has left the
// group. The pid namespace outerfence.LinuxBwrapArgv creates ends it instead, when
// bwrap's pid 1 dies (see TestGeminiLinuxReap_*'s session grandchild).
func killProcessGroup(cmd *exec.Cmd) error {
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}
