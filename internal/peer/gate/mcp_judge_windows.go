//go:build windows

package gate

import (
	"github.com/peerrobots/peerrobots/internal/peer/procjob"
	"os"
	"os/exec"
	"sync"
)

type mcpJudgeProcess struct {
	cmd *exec.Cmd
	mu  sync.Mutex
	job *procjob.Job
}

func prepareMCPJudgeProcess(cmd *exec.Cmd) *mcpJudgeProcess {
	p := &mcpJudgeProcess{cmd: cmd}
	cmd.Cancel = p.kill
	return p
}
func (p *mcpJudgeProcess) start() error {
	// Do not hold mu across StartContained: its strict setup-failure path reaps
	// the suspended child, and exec's context watcher may call kill while waiting.
	job, e := procjob.StartContained(p.cmd)
	p.mu.Lock()
	p.job = job
	p.mu.Unlock()
	return e
}

func (p *mcpJudgeProcess) kill() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job != nil {
		return p.job.Terminate()
	}
	if p.cmd.Process != nil {
		return p.cmd.Process.Kill()
	}
	return os.ErrProcessDone
}
func (p *mcpJudgeProcess) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job != nil {
		_ = p.job.Close()
		p.job = nil
	}
}
