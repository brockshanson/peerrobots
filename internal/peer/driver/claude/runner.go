package claude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/leash"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

// Runner abstracts process launch so Invoke is injectable/fakeable for
// tests, mirroring internal/peer/driver/codex/runner.go and
// internal/peer/driver/gemini/runner.go.
//
// env, when non-nil, REPLACES the subprocess environment wholesale (os/exec
// semantics) — it is how the driver hands `claude` the secrets-allowlisted
// environment (secrets.go). nil env inherits this process's environment,
// which was byte-for-byte this seat's ENTIRE behaviour before the
// allowlist; every production call site now passes a non-nil, allowlisted
// slice, and nil stays reachable only for a caller that deliberately wants
// the old inherit behaviour (none exists in this tree today).
//
// pidCB remains independent of opt-in telemetry. Legacy injected runners keep
// this interface; production ExecRunner also implements StreamingRunner.
//
// ExecRunner.Run (below) is ALSO the roster gate: it reads the
// subprocess's --output-format stream-json output one NDJSON line at a
// time, verifies the FIRST line is a system/init record whose tool roster
// matches expectedRosterTools exactly, and kills the child before reading
// any further output on a mismatch — see roster.go's readGatedStream doc
// comment for the fail-closed contract. A fake Runner used by this
// package's non-live tests does not run this gate at all (it has no real
// subprocess to gate); roster_wire_test.go covers the gate itself against a
// real spawned process, not a fake.
type Runner interface {
	Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, pidCB func(pid int)) (stdout []byte, err error)
}

// StreamingRunner is optional so existing injected buffered runners remain valid.
// The tap receives only records admitted by the existing roster gate.
type StreamingRunner interface {
	RunWithTap(context.Context, string, []string, string, []string, *bytes.Buffer, *provstream.Tap, func(int)) ([]byte, error)
}

// ExecRunner is the real Runner, backed by os/exec.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, pidCB func(pid int)) ([]byte, error) {
	if err := selfcheck.Rehearsed(ctx); err != nil {
		return nil, err
	}
	return (ExecRunner{}).RunWithTap(ctx, name, args, dir, env, stderrW, nil, pidCB)
}

func (ExecRunner) RunWithTap(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	if err := selfcheck.Rehearsed(ctx); err != nil {
		return nil, err
	}
	runCtx, cancel, watchedStderr, watcher := signin.Watch(ctx, stderrW)
	defer cancel()
	cmd := winshim.CommandContext(runCtx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stderr = watchedStderr
	setProcessGroup(cmd)
	cmd.Cancel = func() error {
		killProcess(cmd)
		return nil
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}

	if err := startProcess(cmd); err != nil {
		return nil, err
	}
	defer releaseProcess(cmd)
	defer leash.Hold(cmd.Process.Pid)()
	if pidCB != nil {
		pidCB(cmd.Process.Pid)
	}

	lines, mismatch, readErr := readGatedStreamObserved(stdoutPipe, offeredTools(args), tap, sentToken(env), func() { tap.Started(cmd.Process.Pid) })
	if mismatch != nil {
		killProcess(cmd)
		waitBounded(cmd, 2*time.Second)
		watcher.Release()
		if stderrW != nil {
			mismatch.Stderr = truncate(string(hideToken(stderrW.Bytes(), sentToken(env))), 2000)
		}
		return nil, watcher.Result(mismatch)
	}

	if readErr != nil {
		tap.RecordScannerError(readErr)
	}
	waitErr := cmd.Wait()

	if readErr != nil {
		if errors.Is(readErr, errNoStreamOutput) {
			switch {
			case ctx.Err() != nil:
				return nil, watcher.Result(&notStartedError{fmt.Errorf("claude: %w before any output was produced (process: %v)", ctx.Err(), waitErr)})
			case waitErr != nil:
				return nil, watcher.Result(&notStartedError{fmt.Errorf("claude: process exited before producing any output: %w", waitErr)})
			default:
				return nil, watcher.Result(&notStartedError{errors.New("claude: process exited cleanly (status 0) but produced no output at all")})
			}
		}
		if waitErr != nil {
			return reassembleStreamJSON(lines), watcher.Result(fmt.Errorf("claude: stream read error: %v (process also exited with: %w)", readErr, waitErr))
		}
		return reassembleStreamJSON(lines), watcher.Result(fmt.Errorf("claude: stream read error: %w", readErr))
	}
	return reassembleStreamJSON(lines), watcher.Result(waitErr)
}

type notStartedError struct{ err error }

func (e *notStartedError) Error() string { return e.err.Error() }
func (e *notStartedError) Unwrap() error { return e.err }

func waitBounded(cmd *exec.Cmd, timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}
