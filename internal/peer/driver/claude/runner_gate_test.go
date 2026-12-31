package claude

import (
	"bytes"
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
)

func TestExecRunner_GateKillsOnMismatch_WireLevel(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}

	script := `printf '{"type":"system","subtype":"init","tools":["Bash","Glob","Grep","Read"],"mcp_servers":[]}\n'; sleep 5; printf '{"type":"result","result":"should never be read"}\n'`

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	start := time.Now()
	stdout, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", script}, "", nil, &bytes.Buffer{}, nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected a roster mismatch error, got nil")
	}
	var mismatch *RosterMismatchError
	if !errorsAsRosterMismatch(err, &mismatch) {
		t.Fatalf("expected *RosterMismatchError, got %T: %v", err, err)
	}
	if len(mismatch.Got) != 4 {
		t.Fatalf("mismatch.Got = %v, want the observed 4-tool roster", mismatch.Got)
	}
	if stdout != nil {
		t.Fatalf("stdout must be nil on a killed mismatch, got %q", stdout)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("gate took %s — the mismatched process was not killed before its sleep; the wire is not actually gated", elapsed)
	}
}

func TestExecRunner_GateAllowsMatch_WireLevel(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}

	script := `printf '{"type":"system","subtype":"init","tools":["Glob","Grep","Read"],"mcp_servers":[],"session_id":"wire-1"}\n'; ` +
		`printf '{"type":"result","result":"wire ok","session_id":"wire-1"}\n'`

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	stdout, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", script}, "", nil, &bytes.Buffer{}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	parsed, perr := parseClaudeEnvelope(stdout)
	if perr != nil {
		t.Fatalf("ExecRunner.Run's reassembled stdout did not parse: %v (stdout=%s)", perr, stdout)
	}
	if parsed.Body != "wire ok" {
		t.Fatalf("parsed.Body = %q, want %q", parsed.Body, "wire ok")
	}
}

func TestExecRunner_LoginURLCancelsFakeSeat(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	start := time.Now()
	_, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", "printf 'Authenticate at https://login.example.test/device\\n' >&2; exec sleep 30"}, "", nil, &stderr, nil)
	if !signin.IsLoginURLError(err) {
		t.Fatalf("Run error = %T %v, want LoginURLError", err, err)
	}
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Fatalf("login URL took %s, want under five seconds", elapsed)
	}
}

func TestExecRunner_PidCallback_StillFiresBeforeGate(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	script := `printf '{"type":"system","subtype":"init","tools":["Bash"],"mcp_servers":[]}\n'`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var gotPid int
	_, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", script}, "", nil, &bytes.Buffer{}, func(pid int) { gotPid = pid })
	if err == nil {
		t.Fatal("expected a roster mismatch")
	}
	if gotPid == 0 {
		t.Fatal("pid callback never fired, even though the process spawned")
	}
}

func TestExecRunner_EOFBeforeInit_IsNotAMismatch(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	script := `echo 'authentication failed: invalid api key' >&2; exit 1`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var stderrBuf bytes.Buffer
	stdout, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", script}, "", nil, &stderrBuf, nil)
	if err == nil {
		t.Fatal("expected an error (the process exited nonzero with no output)")
	}
	var mismatch *RosterMismatchError
	if errorsAsRosterMismatch(err, &mismatch) {
		t.Fatalf("EOF-before-init must NOT classify as a roster mismatch (no contract was ever reached to break), got %+v", mismatch)
	}
	if stdout != nil {
		t.Fatalf("stdout must be nil, got %q", stdout)
	}
	if !bytes.Contains(stderrBuf.Bytes(), []byte("authentication failed")) {
		t.Fatalf("stderrW = %q, want it to carry the process's real stderr", stderrBuf.String())
	}
}

func TestExecRunner_CtxCancelBeforeInit_IsNotAMismatch(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	script := `sleep 5`

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	stdout, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", script}, "", nil, &bytes.Buffer{}, nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected a context-deadline error")
	}
	var mismatch *RosterMismatchError
	if errorsAsRosterMismatch(err, &mismatch) {
		t.Fatalf("a ctx-cancelled process with no output must NOT classify as a roster mismatch, got %+v", mismatch)
	}
	if stdout != nil {
		t.Fatalf("stdout must be nil, got %q", stdout)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("took %s — the process was not actually cancelled promptly by ctx", elapsed)
	}
}

func TestExecRunner_MismatchCarriesStderr(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	script := `echo 'warning: a plugin registered an extra tool' >&2; ` +
		`printf '{"type":"system","subtype":"init","tools":["Bash","Glob","Grep","Read"],"mcp_servers":[]}\n'`

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var stderrBuf bytes.Buffer
	_, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", script}, "", nil, &stderrBuf, nil)
	var mismatch *RosterMismatchError
	if !errorsAsRosterMismatch(err, &mismatch) {
		t.Fatalf("expected *RosterMismatchError, got %T: %v", err, err)
	}
	if mismatch.Stderr == "" {
		t.Fatal("mismatch.Stderr is empty — the review-caught fix (attach stderr to real mismatches) did not land")
	}
	if !bytes.Contains([]byte(mismatch.Stderr), []byte("a plugin registered an extra tool")) {
		t.Fatalf("mismatch.Stderr = %q, want it to carry the process's real stderr", mismatch.Stderr)
	}
	if !bytes.Contains([]byte(mismatch.Error()), []byte("a plugin registered an extra tool")) {
		t.Fatalf("mismatch.Error() = %q, want it to include the stderr text too (this is what an envelope's error.message will show)", mismatch.Error())
	}
}

func errorsAsRosterMismatch(err error, target **RosterMismatchError) bool {
	if m, ok := err.(*RosterMismatchError); ok {
		*target = m
		return true
	}
	return false
}

func TestExecRunner_NothingWritesStderrAfterAMismatchReturns(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skipf("setsid not on PATH: %v", err)
	}
	script := `setsid sh -c 'i=0; while [ $i -lt 400 ]; do echo late >&2; sleep 0.01; i=$((i+1)); done' & ` +
		`sleep 0.2; printf '{"type":"system","subtype":"init","tools":["Bash"],"mcp_servers":[]}\n'; sleep 5`
	var stderrBuf bytes.Buffer
	_, err := ExecRunner{}.Run(context.Background(), "sh", []string{"-c", script}, "", nil, &stderrBuf, nil)
	var mismatch *RosterMismatchError
	if !errorsAsRosterMismatch(err, &mismatch) || mismatch.Stderr == "" {
		t.Fatalf("want a mismatch with its stderr, got %T: %v", err, err)
	}
	before := stderrBuf.Len()
	time.Sleep(300 * time.Millisecond)
	if after := stderrBuf.Len(); after != before {
		t.Fatalf("stderr grew from %d to %d bytes after Run returned", before, after)
	}
}
