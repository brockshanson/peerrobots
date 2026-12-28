package gemini

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/leash"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

// Runner abstracts process launch so Invoke is injectable/fakeable for
// tests, mirroring internal/peer/driver/codex/runner.go — including its
// nil-safe *provstream.Tap parameter. tap == nil is byte-for-byte today's
// behaviour.
type Runner interface {
	// Run executes name with args in dir (empty dir means the calling
	// process's own cwd) and returns captured stdout; stderr is written to
	// stderrW (may be nil to discard). A non-nil error means the process
	// could not be started or exited non-zero — callers must still inspect
	// stdout, because agy's own JSON envelope status is the reliable success
	// signal, never the exit code alone.
	//
	// env, when non-nil, REPLACES the subprocess environment wholesale
	// (os/exec semantics) — it is how the driver hands agy its
	// engagement-scoped HOME (fenceconfig.go). nil env inherits this
	// process's environment.
	//
	// pidCB is a nil-safe pid callback — see codex/runner.go's Runner.Run
	// doc comment for the full rationale; this mirrors it exactly, including
	// firing on both the tap and no-tap paths.
	Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(pid int)) (stdout []byte, err error)
}

// ExecRunner is the real Runner, backed by os/exec.
type ExecRunner struct{}

const pipeGrace = 2 * time.Second

func (ExecRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(pid int)) ([]byte, error) {
	if err := selfcheck.Rehearsed(ctx); err != nil {
		return nil, err
	}
	runCtx, cancel, watchedStderr, watcher := signin.Watch(ctx, stderrW)
	defer cancel()
	cmd := winshim.CommandContext(runCtx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stderr = watchedStderr
	// New session: no controlling terminal, so a signed-out agy refuses rather than opening a browser sign-in; on Linux it also makes agy a group leader for the kill below.
	setSpawnAttrs(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = pipeGrace

	// stdout is an *os.File pipe this function reads itself, never
	// StdoutPipe or a bytes.Buffer: either makes the read end EOF only when
	// every holder of the write end exits. Reading it here lets Run set a
	// deadline once the provider is gone (see pipeGrace).
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	cmd.Stdout = w
	err = cmd.Start()
	w.Close()
	if err != nil {
		return nil, err
	}
	release := leash.Hold(cmd.Process.Pid)
	if tap != nil {
		tap.Started(cmd.Process.Pid)
	}
	if pidCB != nil {
		pidCB(cmd.Process.Pid)
	}

	waited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = killProcessGroup(cmd)
		release()
		_ = r.SetReadDeadline(time.Now().Add(pipeGrace))
		waited <- err
	}()

	var captured []byte
	var copyErr error
	if tap == nil {
		captured, copyErr = io.ReadAll(deadlineIsEOF{r})
	} else {
		captured, copyErr = provstream.CopyAndTap(deadlineIsEOF{r}, tap)
	}
	waitErr := <-waited
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		// The provider itself exited cleanly; only a descendant still held
		// stderr. That is the debris above, not the provider's failure.
		waitErr = nil
	}
	if copyErr != nil {
		if tap != nil {
			tap.RecordScannerError(copyErr)
		} else if waitErr == nil {
			waitErr = copyErr
		}
	}
	return captured, watcher.Result(waitErr)
}

type deadlineIsEOF struct{ f *os.File }

func (d deadlineIsEOF) Read(p []byte) (int, error) {
	n, err := d.f.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = io.EOF
	}
	return n, err
}
