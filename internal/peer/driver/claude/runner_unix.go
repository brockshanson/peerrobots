//go:build unix

package claude

import (
	"os/exec"
	"syscall"

	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcess sends SIGKILL to cmd's entire process group (negative pid,
// valid because setProcessGroup made this process its own group leader, so
// pgid == pid).
func killProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

func startProcess(cmd *exec.Cmd) error { return procwall.Start(cmd) }

func releaseProcess(*exec.Cmd) {}
