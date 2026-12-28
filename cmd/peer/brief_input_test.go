package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type briefCaptureLauncher struct {
	detachTestLauncher
	t      *testing.T
	caller string
	root   string
	calls  int
	hire   bool
}

func (l *briefCaptureLauncher) FenceAdvisory(fence.Request) string { return "TEST FENCE ADVISORY\n" }
func (l *briefCaptureLauncher) Invoke(_ context.Context, e *driver.Engagement, request string) (*envelope.Envelope, error) {
	l.calls++
	row, err := registry.Load(l.root, e.EngagementID)
	if err != nil {
		l.t.Fatal(err)
	}
	persisted, err := os.ReadFile(row.Brief.Path)
	if err != nil {
		l.t.Fatal(err)
	}
	if string(persisted) != request {
		l.t.Fatalf("persisted/provider mismatch: %q / %q", persisted, request)
	}
	if !strings.HasSuffix(request, l.caller) {
		l.t.Fatalf("caller bytes changed: request=%q caller=%q", request, l.caller)
	}
	artifactPath := filepath.Join(*e.Workdir, e.EngagementID+".result")
	expected := fmt.Sprintf(expectedBriefArtifactTemplate, artifactPath)
	if l.hire {
		expected += "TEST FENCE ADVISORY\n"
		if row.SkipsSharedLedger() {
			expected += "This hire is not recorded in an issue tracker. Do not run bd.\n\n---\n\n"
		} else {
			expected += expectedBriefLedger
		}
	}
	expected += l.caller
	if request != expected {
		l.t.Fatalf("composed request mismatch: got=%q want=%q", request, expected)
	}
	return nil, errors.New("offline capture complete")
}

func briefHarness(t *testing.T, hire bool, caller string) (*briefCaptureLauncher, *os.File, *os.File, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", "")
	t.Setenv("APPDATA", root)
	t.Setenv("LOCALAPPDATA", root)
	for key, dir := range map[string]string{"PEER_REGISTRY_ROOT": "registry", "PEER_BLOB_ROOT": "blobs", "PEER_ENVELOPE_ROOT": "envelopes", "PEER_SCRATCH_ROOT": "scratch", "PEERROBOTS_LOG_DIR": "events"} {
		t.Setenv(key, filepath.Join(root, dir))
	}
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	if hire {
		repo := t.TempDir()
		for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "fixture"}} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git fixture: %v %s", err, out)
			}
		}
		t.Chdir(repo)
	}
	launcher := &briefCaptureLauncher{t: t, caller: caller, root: filepath.Join(root, "registry"), hire: hire}
	oldAsk, oldHire := resolveAskLauncher, resolveHireLauncher
	t.Cleanup(func() { resolveAskLauncher = oldAsk; resolveHireLauncher = oldHire })
	resolve := func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		if seat != "codex" {
			return nil, "", "", fmt.Errorf("unknown seat")
		}
		return launcher, model, effort, nil
	}
	resolveAskLauncher = resolve
	resolveHireLauncher = resolve
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	return launcher, stdout, stderr, root
}

func withBriefStdin(t *testing.T, value string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(p, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

func testBriefSources(t *testing.T, hire bool) {
	for _, source := range []string{"argv", "stdin", "file", "file-equals", "whitespace", "delimiter", "flags-before", "flags-after", "file-flags-before", "file-flags-after", "stdin-flags-after", "dash-after-delimiter", "literal-dash-file"} {
		t.Run(source, func(t *testing.T) {
			sentinel := filepath.Join(t.TempDir(), "executed")
			caller := "quoted ' \" `touch " + sentinel + "`\n$(touch " + sentinel + ")\\ $HOME\ntrailing\n"
			if source == "whitespace" {
				caller = " \t\n"
			}
			if source == "delimiter" {
				caller = "--model=literal\n"
			}
			l, out, errout, _ := briefHarness(t, hire, caller)
			args := []string{"codex", caller}
			switch source {
			case "stdin", "stdin-flags-after", "dash-after-delimiter":
				withBriefStdin(t, caller)
				args = []string{"codex", "-"}
				if source == "stdin-flags-after" {
					args = append(args, "--model=test-model")
				}
				if source == "dash-after-delimiter" {
					args = []string{"codex", "--", "-"}
				}
			case "file", "file-equals", "file-flags-before", "file-flags-after", "literal-dash-file":
				p := filepath.Join(t.TempDir(), "caller")
				os.WriteFile(p, []byte(caller), 0600)
				args = []string{"codex", "--brief-file", p}
				if source == "literal-dash-file" {
					caller = "-"
					l.caller = caller
					os.WriteFile(p, []byte(caller), 0600)
				}
				if source == "file-flags-before" {
					args = append([]string{"--model", "test-model"}, args...)
				}
				if source == "file-flags-after" {
					args = append(args, "--model=test-model")
				}
				if source == "file-equals" {
					args = []string{"codex", "--brief-file=" + p}
				}
			case "delimiter":
				args = []string{"codex", "--", caller}
			case "flags-before":
				args = []string{"--model", "test-model", "codex", caller}
			case "flags-after":
				args = []string{"codex", caller, "--model=test-model"}
			}
			handler := runAsk
			if hire {
				handler = runHire
			}
			code := handler(args, out, errout)
			if l.calls != 1 || code != exitProviderFailed {
				t.Fatalf("calls=%d exit=%d stderr=%s", l.calls, code, readFile(t, errout.Name()))
			}
			if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
				t.Fatalf("shell-looking content executed: %v", err)
			}
		})
	}
}
func TestAskBriefSources(t *testing.T)  { testBriefSources(t, false) }
func TestHireBriefSources(t *testing.T) { testBriefSources(t, true) }

func TestBriefInputFailuresCreateNothing(t *testing.T) {
	for _, hire := range []bool{false, true} {
		t.Run(fmt.Sprint(hire), func(t *testing.T) {
			for _, kind := range []string{"empty-argv", "empty-file", "empty-stdin", "missing-file", "unreadable-file", "nul", "invalid-utf8", "conflict", "stdin-conflict", "duplicate", "missing-value", "dash-file", "invalid-seat", "stdin-error"} {
				t.Run(kind, func(t *testing.T) {
					l, out, errout, root := briefHarness(t, hire, "")
					p := filepath.Join(t.TempDir(), "input")
					os.WriteFile(p, []byte("contents"), 0600)
					args := []string{"codex", ""}
					want := exitUsage
					switch kind {
					case "empty-file":
						os.WriteFile(p, nil, 0600)
						args = []string{"codex", "--brief-file", p}
					case "empty-stdin":
						withBriefStdin(t, "")
						args = []string{"codex", "-"}
					case "missing-file":
						args = []string{"codex", "--brief-file", p + "-absent"}
						want = exitTransactionError
					case "unreadable-file":
						args = []string{"codex", "--brief-file", filepath.Dir(p)}
						want = exitTransactionError
					case "nul":
						args = []string{"codex", "a\x00b"}
					case "invalid-utf8":
						args = []string{"codex", string([]byte{255})}
					case "conflict":
						args = []string{"codex", "brief", "--brief-file", p}
					case "stdin-conflict":
						args = []string{"codex", "-", "--brief-file", p}
					case "duplicate":
						args = []string{"codex", "--brief-file", p, "--brief-file=" + p}
					case "missing-value":
						args = []string{"codex", "--brief-file"}
					case "dash-file":
						args = []string{"codex", "--brief-file=-"}
					case "stdin-error":
						args = []string{"codex", "-"}
						old := os.Stdin
						f, err := os.Open(p)
						if err != nil {
							t.Fatal(err)
						}
						f.Close()
						os.Stdin = f
						t.Cleanup(func() { os.Stdin = old })
						want = exitTransactionError
					case "invalid-seat":
						args = []string{"invalid", "-"}
						old := os.Stdin
						os.Stdin = nil
						t.Cleanup(func() { os.Stdin = old })
					}
					handler := runAsk
					if hire {
						handler = runHire
					}
					if got := handler(args, out, errout); got != want {
						t.Fatalf("exit=%d want=%d stderr=%s", got, want, readFile(t, errout.Name()))
					}
					if l.calls != 0 {
						t.Fatalf("launched %d", l.calls)
					}
					entries, err := os.ReadDir(root)
					if err != nil {
						t.Fatal(err)
					}
					if len(entries) != 0 {
						t.Fatalf("created state: %v", entries)
					}
				})
			}
		})
	}
}

type brokenBriefReader struct{}

func (brokenBriefReader) Read([]byte) (int, error) { return 0, errors.New("read denied") }
func TestBriefInputReadFailure(t *testing.T) {
	if _, code, err := readBriefInput([]string{"codex", "-"}, "", brokenBriefReader{}); code != exitTransactionError || err == nil {
		t.Fatalf("exit=%d error=%v", code, err)
	}
}

type briefDetachAskLauncher struct{ detachTestLauncher }
type briefDetachHireLauncher struct{ hireDetachTestLauncher }

func resolveBriefDetachAskLauncher(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
	return &briefDetachAskLauncher{}, model, effort, nil
}
func resolveBriefDetachHireLauncher(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
	return &briefDetachHireLauncher{}, model, effort, nil
}

// Publish only complete fake-provider captures: the parent waits for existence.
func publishBriefCapture(path string, request []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".brief-capture-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(request); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (l *briefDetachAskLauncher) Invoke(ctx context.Context, e *driver.Engagement, request string) (*envelope.Envelope, error) {
	env, err := l.detachTestLauncher.Invoke(ctx, e, request)
	if writeErr := publishBriefCapture(os.Getenv("PEER_TEST_BRIEF_CAPTURE"), []byte(request)); writeErr != nil {
		return nil, writeErr
	}
	return env, err
}
func (l *briefDetachHireLauncher) Invoke(ctx context.Context, e *driver.Engagement, request string) (*envelope.Envelope, error) {
	env, err := l.hireDetachTestLauncher.Invoke(ctx, e, request)
	if writeErr := publishBriefCapture(os.Getenv("PEER_TEST_BRIEF_CAPTURE"), []byte(request)); writeErr != nil {
		return nil, writeErr
	}
	return env, err
}
func TestAskDetachBriefFileFrozen(t *testing.T)    { testDetachedBriefFileFrozen(t, false) }
func TestHireBriefDetachedFileFrozen(t *testing.T) { testDetachedBriefFileFrozen(t, true) }
func testDetachedBriefFileFrozen(t *testing.T, hire bool) {
	h := newHireDetachHarness(t)
	root := t.TempDir()
	input := filepath.Join(root, "input")
	capture := filepath.Join(root, "provider-request")
	release := filepath.Join(root, "release")
	sentinel := filepath.Join(root, "provider-id")
	original := "quotes ' \" `literal`\n$(literal) $HOME\\\n"
	if err := os.WriteFile(input, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	verb := "ask"
	if hire {
		verb = "hire"
	}
	cmd := exec.Command(h.bin, "-test.run=^$", "--", verb, "codex", "--brief-file", input, "--detach")
	cmd.Dir = h.repoRoot
	cmd.Env = append(os.Environ(), detachHelperEnv+"=1", "PEER_HIRE_NO_BEAD=1", "PEER_REGISTRY_ROOT="+h.registryRoot, "PEER_BLOB_ROOT="+h.blobRoot, "PEER_ENVELOPE_ROOT="+h.envelopeRoot, "PEERROBOTS_LOG_DIR="+h.logDir, "PEER_SCRATCH_ROOT="+filepath.Join(root, "scratch"), "PEER_TEST_BRIEF_CAPTURE="+capture, "PEER_TEST_DETACH_RELEASE="+release, "PEER_TEST_DETACH_SENTINEL="+sentinel, "PEER_TEST_HIRE_RELEASE_DIR="+h.releaseDir, detachedWorkerDoneDirEnv+"="+h.workerDoneDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("parent: %v %s", err, stderr.String())
	}
	id := strings.TrimSpace(string(out))
	row, err := registry.Load(h.registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	minted, err := os.ReadFile(row.Brief.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(minted), original) {
		t.Fatalf("mint changed input: %q", minted)
	}
	if err := os.WriteFile(input, []byte("changed after mint"), 0600); err != nil {
		t.Fatal(err)
	}
	if hire {
		h.release(t, id)
	} else {
		if err := os.WriteFile(release, []byte("go"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	waitForWrittenFile(t, capture)
	provider, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(provider, minted) {
		t.Fatalf("worker request differs from immutable blob: %q / %q", provider, minted)
	}
	h.waitForState(t, id, registry.StateIdle)
	waitForDetachedQuiescence(t, h.registryRoot, h.workerDoneDir, id)
}

const expectedBriefArtifactTemplate = "ASSIGNED OUTPUT PATH — this is not optional.\n\nWrite your complete answer to this exact file (plain text or Markdown):\n\n  %s\n\nThe terminal/chat messages you produce during this turn are NOT the\ndeliverable and are not read as one — only that file is. If the file is\nmissing or empty when this turn ends, the engagement fails, even if you\nprinted a complete answer to the terminal. Overwrite the file if it\nalready exists; create parent directories are unnecessary, they already\nexist.\n\nWriting your answer to this one assigned path is Peer's own delivery\nchannel. It is required and permitted even when the request asks you not\nto modify files or run tools. Instructions not to modify files apply to\nthe user's workspace, not to this assigned path.\n\nEverything below this line is the actual request.\n\n"
const expectedBriefLedger = "LEDGER BROKER — read before touching bd.\n\nYour worktree is fenced: you cannot reach the shared bd/Dolt server, and\nrunning the `bd` CLI directly will fail (or, if it appears to succeed,\nis not to be trusted). To record bead state, append one JSON line per\nintent to .peerrobots/ledger-intents.jsonl (relative to your working directory), using ONLY these two\noperations:\n\n  {\"op\":\"comment-add\",\"id\":\"<bead-id>\",\"args\":{\"comment\":\"<text>\"}}\n  {\"op\":\"close\",\"id\":\"<bead-id>\",\"args\":{\"reason\":\"<text>\"}}\n\nThe orchestrator reads this file after your turn ends. Comments are applied\nto any bead. Closes are proposals: a close is applied only for the tracking\nbead peer created for this hire, and a close for any other bead, including\nany bead your brief asks you to work on, is held for the orchestrator's\nreview and not applied. Do not attempt to invoke bd yourself.\n\n---\n\n"

func TestBriefInputHelpDoesNotRead(t *testing.T) {
	for _, verb := range []string{"ask", "hire"} {
		t.Run(verb, func(t *testing.T) {
			l, out, errout, root := briefHarness(t, false, "")
			old := os.Stdin
			os.Stdin = nil
			t.Cleanup(func() { os.Stdin = old })
			if code := run([]string{"help", verb}, out, errout); code != exitOK {
				t.Fatalf("help exit=%d", code)
			}
			if l.calls != 0 {
				t.Fatalf("help launched provider")
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("help created state: %v", entries)
			}
		})
	}
}
