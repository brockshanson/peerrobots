package codex

import (
	"bytes"
	"context"
	"io"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver/leash"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

// Runner abstracts process launch so Invoke is injectable/fakeable for
// tests. A real run never touches stdin — Cmd leaves it nil, which
// os/exec connects to the null device, satisfying the `codex exec`
// `</dev/null` requirement without a manual open.
//
// The tap parameter is a nil-safe *provstream.Tap the runner feeds one
// decoded line at a time, mid-run, while still returning the exact same
// capture bytes it always has. tap == nil is byte-for-byte legacy
// behaviour — see TestExecRunner_NilTap_MatchesLegacyBehaviour.
// internal/peer/driver/claude/runner.go deliberately keeps the OLD
// four-argument shape (no tap parameter).
type Runner interface {
	// Run executes name with args in dir (empty dir means the calling
	// process's own cwd) and returns combined captured stdout; stderr is
	// written to stderrW (may be nil to discard). A non-nil error means the
	// process could not be started or exited non-zero.
	//
	// env is the exact environment slice to hand the subprocess (already
	// filtered through this package's secrets allowlist by the caller).
	// nil means "os/exec's own default" (os.Environ() passthrough) —
	// TestExecRunner_NilEnv_MatchesLegacyBehaviour pins that this is
	// unchanged legacy behaviour for any caller that still passes nil,
	// mirroring the tap parameter's nil-safety below.
	//
	// pidCB is a nil-safe pid callback: called at most once, immediately
	// after the subprocess is confirmed started (cmd.Start() returning
	// nil), with cmd.Process.Pid. It fires on EVERY path, independent of
	// tap — the legacy (tap==nil) branch has no other moment to read the
	// pid, since it does not otherwise split Start from Wait; this gives
	// the hire/detach path a pid even when telemetry is off.
	Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(pid int)) (stdout []byte, err error)
}

// ExecRunner is the real Runner, backed by os/exec.
type ExecRunner struct{ stdin *string }

func (r ExecRunner) WithStdin(text string) Runner {
	r.stdin = &text
	return r
}

type stdinRunner interface{ WithStdin(text string) Runner }

// longPrompt is well below 8,191 characters, the most that cmd.exe accepts.
const longPrompt = 4096

func passPrompt(runner Runner, args []string, prompt string) (Runner, []string) {
	if r, ok := runner.(stdinRunner); ok && len(prompt) > longPrompt {
		return r.WithStdin(prompt), append(args, "-")
	}
	return runner, append(args, "--", prompt)
}

func (r ExecRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(pid int)) ([]byte, error) {
	if err := selfcheck.Rehearsed(ctx); err != nil {
		return nil, err
	}
	runCtx, cancel, watchedStderr, watcher := signin.Watch(ctx, stderrW)
	defer cancel()
	cmd := winshim.CommandContext(runCtx, name, args...)
	cmd.Dir = dir
	// cmd.Env left nil (os/exec's own os.Environ() passthrough) when env is
	// nil, so any caller that doesn't construct one keeps today's exact
	// behaviour; Invoke (codex.go) always passes the allowlist-filtered
	// slice on the production path.
	if env != nil {
		cmd.Env = env
	}
	// Without a prompt for it, cmd.Stdin stays nil: os/exec connects it to the
	// null device. `codex exec` blocks forever on an open non-TTY stdin.
	if r.stdin != nil {
		cmd.Stdin = strings.NewReader(*r.stdin)
	}
	cmd.Stderr = watchedStderr
	limits := watchLimits(args, cancel)

	if tap == nil {
		var stdout bytes.Buffer
		cmd.Stdout = io.MultiWriter(&stdout, limits)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		defer leash.Hold(cmd.Process.Pid)()
		if pidCB != nil {
			pidCB(cmd.Process.Pid)
		}
		err := cmd.Wait()
		return stdout.Bytes(), limits.result(watcher.Result(err))
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer leash.Hold(cmd.Process.Pid)()
	tap.Started(cmd.Process.Pid)
	if pidCB != nil {
		pidCB(cmd.Process.Pid)
	}

	captured, copyErr := provstream.CopyAndTap(io.TeeReader(stdoutPipe, limits), tap)
	waitErr := cmd.Wait()
	if copyErr != nil {
		tap.RecordScannerError(copyErr)
	}
	return captured, limits.result(watcher.Result(waitErr))
}
