//go:build unix

package gate

import (
	"os"
	"os/exec"
	"syscall"
)

type mcpJudgeProcess struct{ cmd *exec.Cmd }

func prepareMCPJudgeProcess(cmd *exec.Cmd) *mcpJudgeProcess {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p := &mcpJudgeProcess{cmd}
	cmd.Cancel = p.kill
	return p
}
func (p *mcpJudgeProcess) start() error { return p.cmd.Start() }
func (p *mcpJudgeProcess) kill() error {
	if p.cmd.Process == nil {
		return os.ErrProcessDone
	}
	e := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	if e == syscall.ESRCH {
		return os.ErrProcessDone
	}
	return e
}
func (p *mcpJudgeProcess) release() { _ = p.kill() }
