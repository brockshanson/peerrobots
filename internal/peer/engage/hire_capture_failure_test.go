package engage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

type staleCaptureLockingLauncher struct {
	deliverableWritingLauncher
	worktreeRoot string
	lockPath     string
	lockErr      error
}

type failedInvokeWritingLockingLauncher struct {
	staleCaptureLockingLauncher
}

type currentCaptureLockingLauncher struct {
	deliverableWritingLauncher
	lockPath string
	lockErr  error
}

type emptyCaptureLockingLauncher struct {
	deliverableWritingLauncher
	lockPath string
	lockErr  error
}

func (l *currentCaptureLockingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, err := l.deliverableWritingLauncher.Invoke(ctx, e, brief)
	if err != nil || e.Workdir == nil {
		return env, err
	}
	l.lockPath, l.lockErr = precreateCurrentIndexLock(*e.Workdir)
	return env, nil
}

func (l *emptyCaptureLockingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, err := l.deliverableWritingLauncher.Invoke(ctx, e, brief)
	if err != nil || e.Workdir == nil {
		return env, err
	}
	l.lockPath, l.lockErr = precreateEmptyCurrentIndexLock(*e.Workdir)
	return env, nil
}

func (l *failedInvokeWritingLockingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, invokeErr := l.deliverableWritingLauncher.fakeLauncher.Invoke(ctx, e, brief)
	if e.Workdir != nil {
		if err := os.WriteFile(filepath.Join(*e.Workdir, l.deliverableName), []byte(l.deliverableContent), 0o644); err != nil {
			return env, err
		}
	}
	return env, invokeErr
}

func (l *staleCaptureLockingLauncher) Fence(req fence.Request) (fence.Profile, error) {
	if l.lockPath == "" && l.lockErr == nil {
		entries, err := os.ReadDir(l.worktreeRoot)
		if err != nil {
			l.lockErr = err
		} else {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				l.lockPath, l.lockErr = precreateStaleIndexLock(filepath.Join(l.worktreeRoot, entry.Name()))
				break
			}
			if l.lockPath == "" && l.lockErr == nil {
				l.lockErr = os.ErrNotExist
			}
		}
	}
	return l.deliverableWritingLauncher.Fence(req)
}

func precreateStaleIndexLock(workdir string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--git-path", "index.lock")
	cmd.Dir = workdir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	path := filepath.FromSlash(strings.TrimSpace(string(out)))
	if !filepath.IsAbs(path) {
		path = filepath.Join(workdir, path)
	}
	if err := os.WriteFile(path, []byte("stale lock\n"), 0o644); err != nil {
		return "", err
	}
	staleAt := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, staleAt, staleAt); err != nil {
		return "", err
	}
	return path, nil
}

func precreateCurrentIndexLock(workdir string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--git-path", "index.lock")
	cmd.Dir = workdir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	path := filepath.FromSlash(strings.TrimSpace(string(out)))
	if !filepath.IsAbs(path) {
		path = filepath.Join(workdir, path)
	}
	if err := os.WriteFile(path, []byte("current lock\n"), 0o644); err != nil {
		return "", err
	}
	// Make the ordering independent of filesystem timestamp precision: Invoke
	// happens after invokingStartedAt, and this timestamp is demonstrably later.
	currentAt := time.Now().Add(time.Second)
	if err := os.Chtimes(path, currentAt, currentAt); err != nil {
		return "", err
	}
	return path, nil
}

func precreateEmptyCurrentIndexLock(workdir string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--git-path", "index.lock")
	cmd.Dir = workdir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	path := filepath.FromSlash(strings.TrimSpace(string(out)))
	if !filepath.IsAbs(path) {
		path = filepath.Join(workdir, path)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		return "", err
	}
	currentAt := time.Now().Add(time.Second)
	if err := os.Chtimes(path, currentAt, currentAt); err != nil {
		return "", err
	}
	return path, nil
}

func assertCaptureLockFailure(t *testing.T, opts HireOptions, voice *HireVoice, lockPath, stderr string, wantRowState registry.State) {
	t.Helper()
	if voice == nil {
		t.Fatal("missing failed voice")
	}
	if voice.Refused {
		t.Fatalf("capture lock was misclassified as a refusal: %+v", voice)
	}
	if !voice.Failed {
		t.Fatalf("capture lock left voice successful: %+v", voice)
	}
	if voice.CaptureError == nil {
		t.Fatalf("capture lock did not reach CaptureError: %+v", voice.Capture)
	}
	if voice.Envelope == nil || voice.Envelope.Status != envelope.StatusError {
		t.Fatalf("capture lock envelope = %+v, want status=error", voice.Envelope)
	}
	if voice.Envelope.Error == nil || voice.Envelope.Error.Code != "worktree_capture_failed" {
		t.Fatalf("capture lock error = %+v, want code=worktree_capture_failed", voice.Envelope.Error)
	}
	lockInfo, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("capture removed or failed to preserve stale lock %s: %v", lockPath, err)
	}
	for _, want := range []string{
		"stale index.lock " + lockPath,
		"mtime " + lockInfo.ModTime().UTC().Format(time.RFC3339Nano),
		"predates seat start",
		"not removed",
	} {
		if !strings.Contains(voice.Envelope.Error.Message, want) {
			t.Fatalf("capture-lock reason %q does not report %q", voice.Envelope.Error.Message, want)
		}
	}
	if !strings.Contains(stderr, "stale index.lock "+lockPath) || !strings.Contains(stderr, "predates seat start") || !strings.Contains(stderr, "not removed") {
		t.Fatalf("capture-lock stderr did not report the stale lock diagnosis:\n%s", stderr)
	}
	if voice.Envelope.Response == nil {
		t.Fatal("capture failure discarded the successful assigned-artifact response")
	}
	payload, err := blob.ReadResponse(opts.BlobRoot, voice.Envelope.Response.SHA256, voice.Envelope.Response.BlobPath)
	if err != nil {
		t.Fatalf("read preserved assigned-artifact response: %v", err)
	}
	if string(payload) != "fake artifact" {
		t.Fatalf("preserved assigned-artifact response = %q, want assigned artifact", payload)
	}
	laneOutput, err := os.ReadFile(filepath.Join(voice.Workdir, "deliverable.txt"))
	if err != nil {
		t.Fatalf("read uncommitted lane output after capture failure: %v", err)
	}
	if string(laneOutput) != "real lane output\n" {
		t.Fatalf("uncommitted lane output = %q, want real lane output", laneOutput)
	}
	stored, err := envelope.ReadTurn(opts.EnvelopeRoot, voice.EngagementID, 1)
	if err != nil {
		t.Fatalf("read persisted capture-failure envelope: %v", err)
	}
	if stored.Status != envelope.StatusError || stored.Error == nil || !strings.Contains(stored.Error.Message, lockPath) {
		t.Fatalf("persisted envelope = %+v, want error naming %s", stored, lockPath)
	}
	row, err := registry.Load(opts.RegistryRoot, voice.EngagementID)
	if err != nil {
		t.Fatalf("load capture-failure row: %v", err)
	}
	if row.State != wantRowState {
		t.Fatalf("capture-failure row state = %s, want %s", row.State, wantRowState)
	}
}

func TestHire_CaptureLockPreservesEarlierInvokeFailure(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	launcher := &failedInvokeWritingLockingLauncher{staleCaptureLockingLauncher: staleCaptureLockingLauncher{
		deliverableWritingLauncher: deliverableWritingLauncher{
			fakeLauncher:       fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t), invokeErr: errors.New("fixture provider failed")},
			deliverableName:    "deliverable.txt",
			deliverableContent: "lane output survives provider failure\n",
		},
		worktreeRoot: opts.WorktreeRoot,
	}}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if launcher.lockErr != nil {
		t.Fatalf("precreate stale index.lock: %v", launcher.lockErr)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("Hire voices = %d, want 1", len(result.Voices))
	}
	voice := result.Voices[0]
	if voice.Refused || !voice.Failed || voice.Envelope == nil || voice.Envelope.Status != envelope.StatusError || voice.Envelope.Error == nil {
		t.Fatalf("invoke-error capture-lock voice = %+v, want a non-refused failed error", voice)
	}
	if voice.Envelope.Error.Code != "driver_contract_violation" {
		t.Fatalf("capture lock rewrote prior error code to %q, want driver_contract_violation", voice.Envelope.Error.Code)
	}
	for _, want := range []string{"fixture provider failed", "stale index.lock " + launcher.lockPath, "predates seat start", "not removed"} {
		if !strings.Contains(voice.Envelope.Error.Message, want) {
			t.Fatalf("preserved error message %q does not include %q", voice.Envelope.Error.Message, want)
		}
	}
}

func newCaptureLockingLauncher(t *testing.T, worktreeRoot string) *staleCaptureLockingLauncher {
	t.Helper()
	return &staleCaptureLockingLauncher{
		deliverableWritingLauncher: deliverableWritingLauncher{
			fakeLauncher:       fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
			deliverableName:    "deliverable.txt",
			deliverableContent: "real lane output\n",
		},
		worktreeRoot: worktreeRoot,
	}
}

func TestHire_CaptureLockFailsVoiceAndPreservesResponse(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	launcher := newCaptureLockingLauncher(t, opts.WorktreeRoot)

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if launcher.lockErr != nil {
		t.Fatalf("precreate stale index.lock: %v", launcher.lockErr)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("Hire voices = %d, want 1", len(result.Voices))
	}
	assertCaptureLockFailure(t, opts, result.Voices[0], launcher.lockPath, stderr.String(), registry.StateError)
	if len(runner.released) != 1 || !strings.Contains(runner.released[0], "did not succeed") {
		t.Fatalf("capture-failed single voice must release the bead for re-triage, releases=%v", runner.released)
	}
	if len(runner.comments) != 0 {
		t.Fatalf("capture-failed single voice must not report a successful capture comment, comments=%v", runner.comments)
	}
}

func TestHire_CaptureLockNewerThanSeatStartIsReported(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	launcher := &currentCaptureLockingLauncher{deliverableWritingLauncher: deliverableWritingLauncher{
		fakeLauncher:       fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		deliverableName:    "deliverable.txt",
		deliverableContent: "real lane output\n",
	}}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if launcher.lockErr != nil {
		t.Fatalf("create current index.lock: %v", launcher.lockErr)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("Hire voices = %d, want 1", len(result.Voices))
	}
	voice := result.Voices[0]
	if voice.Refused || !voice.Failed || voice.Envelope == nil || voice.Envelope.Status != envelope.StatusError || voice.Envelope.Error == nil || voice.Envelope.Error.Code != "worktree_capture_failed" {
		t.Fatalf("current-lock voice = %+v, want non-refused capture failure", voice)
	}
	lockInfo, err := os.Stat(launcher.lockPath)
	if err != nil {
		t.Fatalf("capture removed current lock %s: %v", launcher.lockPath, err)
	}
	for _, want := range []string{
		"index.lock " + launcher.lockPath,
		"mtime " + lockInfo.ModTime().UTC().Format(time.RFC3339Nano),
		"does not predate seat start",
		"not removed",
	} {
		if !strings.Contains(voice.Envelope.Error.Message, want) {
			t.Fatalf("current-lock reason %q does not report %q", voice.Envelope.Error.Message, want)
		}
	}
	// Git's own capture error can say that a lock "may be stale". The
	// classifier under test is the stronger, machine-owned diagnosis token.
	if strings.Contains(voice.Envelope.Error.Message, "stale index.lock "+launcher.lockPath) {
		t.Fatalf("current-lock reason %q incorrectly classifies the lock as stale", voice.Envelope.Error.Message)
	}
}

func TestHire_CaptureEmptyCurrentIndexLockAfterSeatExit(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	launcher := &emptyCaptureLockingLauncher{deliverableWritingLauncher: deliverableWritingLauncher{
		fakeLauncher:       fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		deliverableName:    "deliverable.txt",
		deliverableContent: "real lane output\n",
	}}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if launcher.lockErr != nil {
		t.Fatalf("create empty current index.lock: %v", launcher.lockErr)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("Hire voices = %d, want 1", len(result.Voices))
	}
	voice := result.Voices[0]
	if voice.Refused || voice.Failed || !voice.Capture.Captured {
		t.Fatalf("empty lock capture = %+v, want a captured successful voice", voice)
	}
	if _, err := os.Stat(launcher.lockPath); !os.IsNotExist(err) {
		t.Fatalf("empty current index.lock %s remains after recovery: %v", launcher.lockPath, err)
	}
	for _, want := range []string{
		"removed a leftover empty " + launcher.lockPath,
		"; retrying capture",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("capture recovery stderr %q does not include %q", stderr.String(), want)
		}
	}
	event := lastEventDataForTest(t, opts.LogDir, voice.EngagementID, string(pevent.EngagementCaptured))
	if got, ok := event["recovered_index_lock"].(string); !ok || got != launcher.lockPath {
		t.Fatalf("capture event recovered_index_lock = %#v, want %q", event["recovered_index_lock"], launcher.lockPath)
	}
}

func TestRecoverCaptureIndexLock_RefusesNonEmptyLock(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	workdir, err := worktree.Create(context.Background(), repoRoot, opts.WorktreeRoot, "eng_nonempty_lock", worktree.BranchName("codex", "eng_nonempty_lock"), "HEAD")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	lockPath, err := precreateCurrentIndexLock(workdir)
	if err != nil {
		t.Fatalf("create current index.lock: %v", err)
	}
	recovered, err := recoverCaptureIndexLock(context.Background(), workdir, hireCaptureOptions{
		RepoRoot:          repoRoot,
		StartedAt:         time.Now().Add(-time.Minute),
		Stderr:            io.Discard,
		ProcessTreeExited: func() bool { return true },
	})
	if err != nil || recovered != "" {
		t.Fatalf("non-empty lock recovery = %q, %v; want refusal", recovered, err)
	}
	if info, err := os.Stat(lockPath); err != nil || info.Size() == 0 {
		t.Fatalf("non-empty lock was altered: info=%+v err=%v", info, err)
	}
}

func TestRecoverCaptureIndexLock_RefusesPreSeatLock(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	workdir, err := worktree.Create(context.Background(), repoRoot, opts.WorktreeRoot, "eng_old_lock", worktree.BranchName("codex", "eng_old_lock"), "HEAD")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	lockPath, err := precreateEmptyCurrentIndexLock(workdir)
	if err != nil {
		t.Fatalf("create empty index.lock: %v", err)
	}
	startedAt := time.Now()
	staleAt := startedAt.Add(-time.Minute)
	if err := os.Chtimes(lockPath, staleAt, staleAt); err != nil {
		t.Fatalf("stamp pre-seat index.lock: %v", err)
	}
	recovered, err := recoverCaptureIndexLock(context.Background(), workdir, hireCaptureOptions{
		RepoRoot:          repoRoot,
		StartedAt:         startedAt,
		Stderr:            io.Discard,
		ProcessTreeExited: func() bool { return true },
	})
	if err != nil || recovered != "" {
		t.Fatalf("pre-seat lock recovery = %q, %v; want refusal", recovered, err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("pre-seat index.lock was removed: %v", err)
	}
}

func TestRecoverCaptureIndexLock_RefusesOutsideLaneGitDir(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	workdir, err := worktree.Create(context.Background(), repoRoot, opts.WorktreeRoot, "eng_outside_lock", worktree.BranchName("codex", "eng_outside_lock"), "HEAD")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	sharedLock := filepath.Join(repoRoot, ".git", "index.lock")
	if err := os.WriteFile(sharedLock, nil, 0o644); err != nil {
		t.Fatalf("write shared index.lock: %v", err)
	}
	currentAt := time.Now().Add(time.Second)
	if err := os.Chtimes(sharedLock, currentAt, currentAt); err != nil {
		t.Fatalf("stamp shared index.lock: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, ".git"), []byte("gitdir: "+filepath.Join(repoRoot, ".git")+"\n"), 0o644); err != nil {
		t.Fatalf("redirect worktree git pointer: %v", err)
	}
	recovered, err := recoverCaptureIndexLock(context.Background(), workdir, hireCaptureOptions{
		RepoRoot:          repoRoot,
		StartedAt:         time.Now().Add(-time.Minute),
		Stderr:            io.Discard,
		ProcessTreeExited: func() bool { return true },
	})
	if err != nil || recovered != "" {
		t.Fatalf("outside lock recovery = %q, %v; want refusal", recovered, err)
	}
	if _, err := os.Stat(sharedLock); err != nil {
		t.Fatalf("outside shared index.lock was removed: %v", err)
	}
	if msg := captureFailureMessage(context.Background(), repoRoot, workdir, io.EOF, time.Now()); strings.Contains(msg, "index.lock") {
		t.Fatalf("the message describes a lock outside the hire's own: %s", msg)
	}
}

func TestRecoverCaptureIndexLock_RefusesLiveSeatProcess(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	workdir, err := worktree.Create(context.Background(), repoRoot, opts.WorktreeRoot, "eng_live_lock", worktree.BranchName("codex", "eng_live_lock"), "HEAD")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	lockPath, err := precreateEmptyCurrentIndexLock(workdir)
	if err != nil {
		t.Fatalf("create empty current index.lock: %v", err)
	}
	recovered, err := recoverCaptureIndexLock(context.Background(), workdir, hireCaptureOptions{
		RepoRoot:          repoRoot,
		StartedAt:         time.Now().Add(-time.Minute),
		Stderr:            io.Discard,
		ProcessTreeExited: func() bool { return false },
	})
	if err != nil || recovered != "" {
		t.Fatalf("live-seat lock recovery = %q, %v; want refusal", recovered, err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("live-seat index.lock was removed: %v", err)
	}
}

func TestHire_CompetingVoices_CaptureLockElectsCleanVoice(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 2
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	launcher := newCaptureLockingLauncher(t, opts.WorktreeRoot)

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if launcher.lockErr != nil {
		t.Fatalf("precreate stale index.lock: %v", launcher.lockErr)
	}
	if len(result.Voices) != 2 || result.GateDecision == nil {
		t.Fatalf("competing capture-lock hire = %+v, want two voices and a gate decision", result)
	}
	var locked *HireVoice
	for _, voice := range result.Voices {
		if voice.Envelope != nil && voice.Envelope.Error != nil && voice.Envelope.Error.Code == "worktree_capture_failed" {
			locked = voice
			break
		}
	}
	assertCaptureLockFailure(t, opts, locked, launcher.lockPath, stderr.String(), registry.StateRetired)
	if result.GateDecision.Source != "single-success" || result.GateDecision.WinnerIndex == 0 {
		t.Fatalf("capture-lock gate decision = %+v, want clean second voice as sole-success winner", result.GateDecision)
	}
	winner := result.Voices[result.GateDecision.WinnerIndex]
	if winner == locked || winner.Failed || winner.Refused {
		t.Fatalf("capture-lock gate winner = %+v, want clean successful voice", winner)
	}
}

func TestResumeHire_MultiVoiceCaptureLockParentElectsCleanVoice(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 2
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	mintLauncher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	mint, err := MintHire(context.Background(), opts, mintLauncher)
	if err != nil {
		t.Fatalf("MintHire: %v", err)
	}
	if mint.Refused || len(mint.Voices) != 2 {
		t.Fatalf("MintHire = %+v, want two admitted voices", mint)
	}
	row, err := registry.Load(opts.RegistryRoot, mint.Voices[0].EngagementID)
	if err != nil || row.Workdir == nil {
		t.Fatalf("load first minted voice workdir: row=%+v err=%v", row, err)
	}
	lockPath, err := precreateStaleIndexLock(*row.Workdir)
	if err != nil {
		t.Fatalf("precreate stale index.lock: %v", err)
	}

	resumeLauncher := &deliverableWritingLauncher{
		fakeLauncher:       fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		deliverableName:    "deliverable.txt",
		deliverableContent: "real lane output\n",
	}
	lockedResult, err := ResumeHire(context.Background(), mint.Voices[0].EngagementID, opts, resumeLauncher)
	if err != nil {
		t.Fatalf("ResumeHire locked voice: %v", err)
	}
	if len(lockedResult.Voices) != 1 {
		t.Fatalf("ResumeHire locked voices = %d, want 1", len(lockedResult.Voices))
	}
	assertCaptureLockFailure(t, opts, lockedResult.Voices[0], lockPath, stderr.String(), registry.StateError)

	cleanResult, err := ResumeHire(context.Background(), mint.Voices[1].EngagementID, opts, resumeLauncher)
	if err != nil {
		t.Fatalf("ResumeHire clean voice: %v", err)
	}
	if len(cleanResult.Voices) != 1 || cleanResult.Voices[0].Failed || cleanResult.Voices[0].Refused {
		t.Fatalf("clean detached voice = %+v, want one successful voice", cleanResult.Voices)
	}
	parentID := lockedResult.Voices[0].Row.ParentEngagementID
	if parentID == nil {
		t.Fatal("locked voice has no detached-hire parent")
	}
	parent, err := registry.Load(opts.RegistryRoot, *parentID)
	if err != nil {
		t.Fatalf("load parent result: %v", err)
	}
	if parent.State != registry.StateIdle || parent.WinnerEngagementID == nil || *parent.WinnerEngagementID != cleanResult.Voices[0].EngagementID {
		t.Fatalf("parent result = %+v, want clean winner %s", parent, cleanResult.Voices[0].EngagementID)
	}
	lockedStored, err := envelope.ReadTurn(opts.EnvelopeRoot, lockedResult.Voices[0].EngagementID, 1)
	if err != nil {
		t.Fatalf("read locked voice from parent result: %v", err)
	}
	if lockedStored.Status != envelope.StatusError || lockedStored.Error == nil || lockedStored.Error.Code != "worktree_capture_failed" || !strings.Contains(lockedStored.Error.Message, "stale index.lock "+lockPath) {
		t.Fatalf("locked voice in parent result = %+v, want failed stale-lock reason", lockedStored)
	}
}
