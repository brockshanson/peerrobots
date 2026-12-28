//go:build windows

package claude

import (
	"os/exec"
	"sync"

	"github.com/peerrobots/peerrobots/internal/peer/procjob"
)

var jobs sync.Map

func setProcessGroup(cmd *exec.Cmd) {}

func startProcess(cmd *exec.Cmd) error {
	job, err := procjob.Start(cmd)
	if err != nil {
		return err
	}
	if job != nil {
		jobs.Store(cmd, job)
	}
	return nil
}

func killProcess(cmd *exec.Cmd) {
	if v, ok := jobs.Load(cmd); ok {
		_ = v.(*procjob.Job).Terminate()
		return
	}
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// releaseProcess closes cmd's job. The job is KILL_ON_JOB_CLOSE, so a
// grandchild still running when Run returns is reaped here rather than
// left holding a pipe.
func releaseProcess(cmd *exec.Cmd) {
	if v, ok := jobs.LoadAndDelete(cmd); ok {
		_ = v.(*procjob.Job).Close()
	}
}
