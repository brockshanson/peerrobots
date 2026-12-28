//go:build unix

// Unix-only by design: both tests exec /usr/bin/env to read the child env.

package codex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

const resumeStdinHelperTERM = "peer-codex-resume-stdin-helper"

func TestMain(m *testing.M) {
	procwall.CheckSaved = func() error { return nil }
	if tools, ok := strings.CutPrefix(os.Getenv("TERM"), offerToolTERM); ok {
		os.Exit(offerTool(tools))
	}
	if os.Getenv("TERM") == resumeStdinHelperTERM {
		data, err := io.ReadAll(os.Stdin)
		if err != nil || len(data) != 0 {
			os.Exit(1)
		}
		fmt.Print(`{"type":"thread.started","thread_id":"stdin-wire-thread"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"resumed subprocess response"}}
{"type":"turn.completed","usage":{}}
`)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestExecRunner_NilEnv_MatchesLegacyBehaviour(t *testing.T) {
	const marker = "PEER_samp0084_NILENV_MARKER"
	const markerValue = "present"
	t.Setenv(marker, markerValue)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stdout, err := ExecRunner{}.Run(ctx, "/usr/bin/env", nil, "", nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("ExecRunner.Run with a nil env failed: %v", err)
	}
	if !strings.Contains(string(stdout), marker+"="+markerValue) {
		t.Fatalf("ExecRunner.Run with env=nil did not inherit this process's %s — cmd.Env is no longer left unset for a nil caller; got:\n%s", marker, stdout)
	}
}

func TestExecRunner_FilteredEnv_ChildSeesOnlyThatSlice(t *testing.T) {
	const canary = "PEER_samp0084_RUNNER_CANARY=leak-should-not-survive"
	base := append(append([]string{}, os.Environ()...), canary)
	filtered := Env(base)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stdout, err := ExecRunner{}.Run(ctx, "/usr/bin/env", nil, "", filtered, nil, nil, nil)
	if err != nil {
		t.Fatalf("ExecRunner.Run with a filtered env failed: %v", err)
	}
	got := strings.Split(strings.TrimRight(string(stdout), "\n"), "\n")

	gotNames := make(map[string]bool, len(got))
	for _, kv := range got {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("/usr/bin/env printed a malformed line %q", kv)
		}
		gotNames[name] = true
	}

	if gotNames["PEER_samp0084_RUNNER_CANARY"] {
		t.Fatalf("child process saw PEER_samp0084_RUNNER_CANARY despite cmd.Env being set to the filtered slice — runner.go's env wiring is not restricting the child at all:\n%s", stdout)
	}
	if !gotNames["PATH"] {
		t.Fatalf("child process did not see PATH from the filtered slice — the allowlist over-filtered or the wiring dropped entries:\n%s", stdout)
	}
	if len(gotNames) != len(filtered) {
		t.Fatalf("child process saw %d distinct variable names, want exactly the %d ExecRunner was handed; got %v from %v", len(gotNames), len(filtered), got, filtered)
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
	_, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", "printf 'Open https://login.example.test/device to sign in\\n' >&2; exec sleep 30"}, "", nil, &stderr, nil, nil)
	if !signin.IsLoginURLError(err) {
		t.Fatalf("Run error = %T %v, want LoginURLError", err, err)
	}
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Fatalf("login URL took %s, want under five seconds", elapsed)
	}
}

func TestAProgramThatFailsTheLinuxCheckNeverGetsTheJob(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS has its own check, and Windows has none")
	}
	root, work := t.TempDir(), t.TempDir()
	getenv := func(key string) string { return map[string]string{"XDG_CONFIG_HOME": root, "HOME": root}[key] }
	configPath, err := seatpaths.ConfigPath(getenv, nil)
	if err := errors.Join(err, seatpaths.Write(configPath, map[string]string{"codex": os.Args[0]})); err != nil {
		t.Fatal(err)
	}
	d := New(Config{Getenv: getenv, WorkspaceWrite: true, BlobRoot: filepath.Join(root, "blobs"), Stderr: &bytes.Buffer{},
		VersionProbe: func() string { return "codex-cli " + codexVersionMeasured }, Environ: func() []string {
			return []string{"PATH=/usr/bin:/bin", "HOME=" + root, "TERM=" + resumeStdinHelperTERM}
		}})
	env, err := d.Invoke(t.Context(), &driver.Engagement{EngagementID: "stand-in", Turn: 1, ModelRequested: "gpt-5.6-codex", Workdir: &work}, "the job")
	if err != nil || env.Error == nil || env.Error.Code != driver.CodeLimitCheckFailed || !env.Error.ProviderNotStarted {
		t.Errorf("a program that can't pass the check: %+v %v", env.Error, err)
	}
}

func TestResume_WiresNullStdinAndParsesSubprocessJSON(t *testing.T) {
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// This test changes process-global stdin to make accidental inheritance
	// observable; do not call t.Parallel here or in a sibling that reads stdin.
	previousStdin := os.Stdin
	os.Stdin = readEnd
	t.Cleanup(func() {
		os.Stdin = previousStdin
		_ = readEnd.Close()
		_ = writeEnd.Close()
	})

	root := t.TempDir()
	wrapper := os.Args[0]
	getenv := func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return root
		}
		return ""
	}
	configPath, err := seatpaths.ConfigPath(getenv, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := seatpaths.Write(configPath, map[string]string{"codex": wrapper}); err != nil {
		t.Fatal(err)
	}
	workdir := filepath.Join(root, "work")
	if err := os.MkdirAll(workdir, 0700); err != nil {
		t.Fatal(err)
	}
	threadID := "stdin-wire-thread"
	d := New(Config{Getenv: getenv, WorkspaceWrite: true, BlobRoot: filepath.Join(root, "blobs"), Environ: func() []string {
		return []string{"PATH=/usr/bin:/bin", "HOME=" + root, "TERM=" + resumeStdinHelperTERM}
	}})
	d.checkJob = nil
	e := &driver.Engagement{
		EngagementID:   "resume-stdin-wire",
		Turn:           2,
		ModelRequested: "gpt-5.6-codex",
		Workdir:        &workdir,
		Continuation:   &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	env, err := d.Resume(ctx, e, "produce the fixture response")
	if err != nil {
		t.Fatalf("Resume returned Go error: %v", err)
	}
	if env.Status != "success" || env.Response == nil {
		t.Fatalf("Resume returned %#v, want a parsed success envelope", env)
	}
	body, err := os.ReadFile(env.Response.BlobPath)
	if err != nil {
		t.Fatalf("read captured response: %v", err)
	}
	if string(body) != "resumed subprocess response" {
		t.Fatalf("captured subprocess response = %q, want fixture JSONL payload", body)
	}
	if env.Continuation.ID == nil || *env.Continuation.ID != threadID {
		t.Fatalf("parsed continuation = %+v, want %q", env.Continuation, threadID)
	}
}

func TestALongPromptGoesThroughStdin(t *testing.T) {
	for _, prompt := range []string{"-", strings.Repeat("é", longPrompt)} {
		runner, args := passPrompt(ExecRunner{}, []string{"-c", `cat; printf '|%s' "$@"`, "sh"}, prompt)
		out, err := runner.Run(context.Background(), "sh", args, "", nil, nil, nil, nil)
		want := "|--|" + prompt
		if len(prompt) > longPrompt {
			want = prompt + "|-"
		}
		if err != nil || string(out) != want {
			t.Fatalf("a %d-byte prompt: %d bytes back, err %v", len(prompt), len(out), err)
		}
	}
	if _, args := passPrompt(&fakeRunner{}, nil, strings.Repeat("x", longPrompt+1)); len(args) != 2 {
		t.Fatalf("a runner with no stdin lost the prompt: %q", args)
	}
}
