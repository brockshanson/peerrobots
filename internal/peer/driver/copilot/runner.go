package copilot

import (
	"bytes"
	"context"

	"github.com/peerrobots/peerrobots/internal/peer/driver/leash"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

// Runner isolates process launch for deterministic capture tests.
type Runner interface {
	Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error)
}

// ExecRunner starts Copilot in a new session, with no controlling terminal.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	if err := selfcheck.Rehearsed(ctx); err != nil {
		return nil, err
	}
	runCtx, cancel, watchedStderr, watcher := signin.Watch(ctx, stderrW)
	defer cancel()
	cmd := winshim.CommandContext(runCtx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stderr = watchedStderr
	setSession(cmd)
	if tap == nil {
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		if err := procwall.Start(cmd); err != nil {
			return nil, err
		}
		defer leash.Hold(cmd.Process.Pid)()
		if pidCB != nil {
			pidCB(cmd.Process.Pid)
		}
		// Wait before reading: return operands evaluate left to right, so stdout.Bytes() first would return only what was written so far.
		err := cmd.Wait()
		return stdout.Bytes(), watcher.Result(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := procwall.Start(cmd); err != nil {
		return nil, err
	}
	defer leash.Hold(cmd.Process.Pid)()
	tap.Started(cmd.Process.Pid)
	if pidCB != nil {
		pidCB(cmd.Process.Pid)
	}
	captured, copyErr := provstream.CopyAndTap(stdout, tap)
	waitErr := cmd.Wait()
	if copyErr != nil {
		tap.RecordScannerError(copyErr)
	}
	return captured, watcher.Result(waitErr)
}
