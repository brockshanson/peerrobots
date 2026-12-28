// hire_detach_voices_e2e_test.go.
//
// Without a seam, askseat.ResolveHireLauncher has no way for either call
// site in this file to inject a fake seat (main.go:572/726 calls it
// directly), and spawnDetachedHireWorker has no seam a test could use to
// make one voice's process fail to start — so no test could drive `peer
// hire --detach --voices N` end-to-end through the REAL cobra/CLI entry
// (runHire -> spawnDetachedHireWorker -> __hire-worker -> ResumeHire ->
// runElectionAndMaybeFinish) without a real provider. Two small seams
// close that gap:
//
//   - resolveHireLauncher (main.go): the ask/hire counterpart pair
//     main.go:56 already has for ask. TestMain (detach_cmd_test.go)
//     swaps this to resolveHireDetachTestLauncher, below, under the
//     same detachHelperEnv re-exec gate the ask e2e uses.
//   - startHireWorkerProcess (main.go): the process-spawn call
//     spawnDetachedHireWorker makes for each admitted voice. Its production
//     value is exactly cmd.Start() — unchanged behaviour, proved by
//     TestHireGate_* and the existing hire/engage suites staying green with
//     no edits. A test can substitute a fake that counts calls and fails
//     the Nth, without touching a real process.
//
// Explicitly OUT OF SCOPE: a 40-trial cross-process last-finisher election
// oracle is a separate, statistical question. What IS in scope here is
// functional, not statistical: does N=1 and N=3 reach the terminal state
// and pick a winner at all, and what actually happens when a voice never
// gets a process. The last case turns out to be a real finding — see
// TestHireDetachVoices_MidFanOutSpawnFailure's doc comment.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

type hireDetachTestLauncher struct{}

func resolveHireDetachTestLauncher(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
	return &hireDetachTestLauncher{}, model, effort, nil
}

func (l *hireDetachTestLauncher) Seat() driver.SeatID { return "codex" }
func (l *hireDetachTestLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (l *hireDetachTestLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}
func (l *hireDetachTestLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		enforcement := fence.Honor
		if slat == fence.SlatFS {
			enforcement = fence.Enforced
		}
		granted[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: enforcement}
	}
	return granted, nil
}

func (l *hireDetachTestLauncher) Resume(context.Context, *driver.Engagement, string) (*envelope.Envelope, error) {
	return nil, nil
}

func (l *hireDetachTestLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	releaseDir := os.Getenv("PEER_TEST_HIRE_RELEASE_DIR")
	releasePath := filepath.Join(releaseDir, e.EngagementID+".release")
	if os.Getenv("PEER_TEST_HIRE_GRANDCHILD") == "1" {
		// A provider-shaped grandchild of the voice worker, for the windows
		// job-kill e2e: killing the worker's pid alone would leave it
		// running. Its pid goes to <id>.gcpid.
		gc := exec.Command(os.Args[0], "-test.run=^$")
		gc.Env = append(os.Environ(), sleeperEnv+"=1")
		if err := gc.Start(); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(releaseDir, e.EngagementID+".gcpid"), []byte(strconv.Itoa(gc.Process.Pid)), 0o644); err != nil {
			return nil, err
		}
	}
	timeout := 5 * time.Second
	if ms := os.Getenv("PEER_TEST_HIRE_INVOKE_TIMEOUT_MS"); ms != "" {
		if n, err := strconv.Atoi(ms); err == nil && n > 0 {
			timeout = time.Duration(n) * time.Millisecond
		}
	}
	failPath := filepath.Join(releaseDir, e.EngagementID+".fail")
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(releasePath); err == nil {
			break
		}
		if _, err := os.Stat(failPath); err == nil {
			return nil, fmt.Errorf("voice %s told to fail by the test", e.EngagementID)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(releasePath); err != nil {
		return nil, fmt.Errorf("release file %s never appeared: %w", releasePath, err)
	}
	if err := os.WriteFile(filepath.Join(releaseDir, e.EngagementID+".gitdir"), []byte(seatfile.AdminDir(*e.Workdir)), 0o644); err != nil {
		return nil, err
	}
	sentinelPath := filepath.Join(releaseDir, e.EngagementID+".sentinel")
	if err := os.WriteFile(sentinelPath, []byte(e.EngagementID), 0o644); err != nil {
		return nil, err
	}
	responseText := "hire voice response " + e.EngagementID
	ref, err := blob.Write(os.Getenv("PEER_BLOB_ROOT"), []byte(responseText))
	if err != nil {
		return nil, err
	}
	if e.Workdir != nil && *e.Workdir != "" {
		if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte(responseText), 0o644); err != nil {
			return nil, err
		}
	}
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(e.Seat),
		DriverTier:      string(l.Tier()),
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(e.ModelRequested),
		Usage:           envelope.UnreportedUsage(),
		Response:        &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		EndedAt:         time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func installHireSpawnFailureAt(callN int) {
	orig := startHireWorkerProcess
	var calls int32
	startHireWorkerProcess = func(cmd *exec.Cmd) error {
		n := int(atomic.AddInt32(&calls, 1))
		if n == callN {
			return fmt.Errorf("test: simulated spawn failure for voice call #%d", n)
		}
		return orig(cmd)
	}
}

const hireSpawnFailAtEnv = "PEER_TEST_HIRE_SPAWN_FAIL_AT"

type hireDetachHarness struct {
	root            string
	repoRoot        string
	registryRoot    string
	blobRoot        string
	envelopeRoot    string
	logDir          string
	releaseDir      string
	workerDoneDir   string
	workerIDs       map[string]struct{}
	bin             string
	invokeTimeoutMS int
	spawnFailAt     int
}

func newHireDetachHarness(t *testing.T) *hireDetachHarness {
	t.Helper()
	root := t.TempDir()
	h := &hireDetachHarness{
		root:          root,
		repoRoot:      gitTestRepoForHireE2E(t),
		registryRoot:  filepath.Join(root, "registry"),
		blobRoot:      filepath.Join(root, "blobs"),
		envelopeRoot:  filepath.Join(root, "envelopes"),
		logDir:        filepath.Join(root, "events"),
		releaseDir:    filepath.Join(root, "release"),
		workerDoneDir: filepath.Join(root, "worker-done"),
		workerIDs:     make(map[string]struct{}),
	}
	if err := os.MkdirAll(h.releaseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.workerDoneDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A terminal row can precede its worker's final capture and lease-stop
	// writes. Every voice observed invoking is a spawned worker; join all of
	// them before this harness's TempDir cleanup, including N=1 and a partial
	// fan-out where some voices never spawn.
	t.Cleanup(func() {
		for id := range h.workerIDs {
			waitForDetachedQuiescence(t, h.registryRoot, h.workerDoneDir, id)
		}
	})
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}
	h.bin = bin
	return h
}

func gitTestRepoForHireE2E(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hire e2e test repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-q", "-m", "initial")
	return dir
}

func (h *hireDetachHarness) runDetachedHire(t *testing.T, voices int) (engagementID string, stderr string) {
	t.Helper()
	cmd := exec.Command(h.bin, "-test.run=^$", "--", "hire", "--detach", "--voices", strconv.Itoa(voices), "codex", "e2e hire brief")
	cmd.Dir = h.repoRoot
	cmd.Env = append(os.Environ(),
		detachHelperEnv+"=1",
		"PEER_HIRE_NO_BEAD=1",
		"PEERROBOTS_DIR="+h.root,
		"PEER_REGISTRY_ROOT="+h.registryRoot,
		"PEER_BLOB_ROOT="+h.blobRoot,
		"PEER_ENVELOPE_ROOT="+h.envelopeRoot,
		"PEERROBOTS_LOG_DIR="+h.logDir,
		"PEER_TEST_HIRE_RELEASE_DIR="+h.releaseDir,
		detachedWorkerDoneDirEnv+"="+h.workerDoneDir,
	)
	if h.invokeTimeoutMS > 0 {
		cmd.Env = append(cmd.Env, "PEER_TEST_HIRE_INVOKE_TIMEOUT_MS="+strconv.Itoa(h.invokeTimeoutMS))
	}
	if h.spawnFailAt > 0 {
		cmd.Env = append(cmd.Env, hireSpawnFailAtEnv+"="+strconv.Itoa(h.spawnFailAt))
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("detached hire parent failed: %v; stderr=%s", err, errBuf.String())
	}
	id := strings.TrimSpace(string(stdout))
	if !strings.HasPrefix(id, "eng_") {
		t.Fatalf("hire --detach stdout=%q, want a durable engagement id only", stdout)
	}
	if voices == 1 {
		h.workerIDs[id] = struct{}{}
		return id, errBuf.String()
	}
	parent, err := registry.Load(h.registryRoot, id)
	if err != nil {
		t.Fatalf("load detached hire parent %s: %v", id, err)
	}
	for i, voiceID := range parent.VoiceEngagementIDs {
		if h.spawnFailAt == i+1 {
			continue
		}
		h.workerIDs[voiceID] = struct{}{}
	}
	return id, errBuf.String()
}

func (h *hireDetachHarness) release(t *testing.T, engagementID string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.releaseDir, engagementID+".release"), []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (h *hireDetachHarness) fail(t *testing.T, engagementID string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.releaseDir, engagementID+".fail"), []byte("fail"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func plantDetachedStaleCaptureLock(workdir string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--git-path", "index.lock")
	cmd.Dir = workdir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	lockPath := filepath.FromSlash(strings.TrimSpace(string(out)))
	if !filepath.IsAbs(lockPath) {
		lockPath = filepath.Join(workdir, lockPath)
	}
	if err := os.WriteFile(lockPath, []byte("stale detached lock\n"), 0o644); err != nil {
		return "", err
	}
	staleAt := time.Now().Add(-time.Minute)
	if err := os.Chtimes(lockPath, staleAt, staleAt); err != nil {
		return "", err
	}
	return lockPath, nil
}

func (h *hireDetachHarness) waitForState(t *testing.T, engagementID string, want registry.State) *registry.Row {
	t.Helper()
	return h.waitForAnyState(t, engagementID, want)
}

func (h *hireDetachHarness) waitForAnyState(t *testing.T, engagementID string, want ...registry.State) *registry.Row {
	t.Helper()
	deadline := time.Now().Add(detachedTestWait)
	var last *registry.Row
	for time.Now().Before(deadline) {
		row, err := registry.Load(h.registryRoot, engagementID)
		if err == nil {
			last = row
			for _, w := range want {
				if row.State == w {
					return row
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("engagement %s never reached state in %v; last row=%+v", engagementID, want, last)
	return nil
}

func eventTypesFor(t *testing.T, logDir, engagementID string) []string {
	t.Helper()
	path := filepath.Join(logDir, pevent.StreamFile)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read event stream %s: %v", path, err)
	}
	var types []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var ev pevent.Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("decode event line %q: %v", line, err)
		}
		if ev.EngagementID == engagementID {
			types = append(types, ev.EventType)
		}
	}
	return types
}

func waitForEventType(t *testing.T, logDir, engagementID string, want pevent.EventType) []string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var types []string
	for time.Now().Before(deadline) {
		types = eventTypesFor(t, logDir, engagementID)
		for _, ty := range types {
			if ty == string(want) {
				return types
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("engagement %s event types = %v, want %s present", engagementID, types, want)
	return nil
}

func TestHireDetachVoices_N1(t *testing.T) {
	h := newHireDetachHarness(t)

	id, _ := h.runDetachedHire(t, 1)

	row := h.waitForState(t, id, registry.StateInvoking)
	if row.ParentEngagementID != nil {
		t.Fatalf("N=1 voice %s has a parent %s; want none (D13)", id, *row.ParentEngagementID)
	}

	h.release(t, id)
	final := h.waitForState(t, id, registry.StateIdle)
	if got, err := os.ReadFile(filepath.Join(h.releaseDir, id+".gitdir")); err != nil || filepath.Base(string(got)) != id {
		t.Errorf("the background job was not given its Git folder: %q %v", got, err)
	}
	if final.WinnerEngagementID != nil {
		t.Fatalf("N=1 row carries WinnerEngagementID=%v; that field is parent-only", final.WinnerEngagementID)
	}

	types := eventTypesFor(t, h.logDir, id)
	found := false
	for _, ty := range types {
		if ty == string(pevent.EngagementStarted) {
			found = true
		}
	}
	if !found {
		t.Fatalf("event stream for %s = %v, want engagement_started present", id, types)
	}
}

func TestHireDetachVoices_N3(t *testing.T) {
	h := newHireDetachHarness(t)
	h.invokeTimeoutMS = 60000

	parentID, _ := h.runDetachedHire(t, 3)

	parentRow, err := registry.Load(h.registryRoot, parentID)
	if err != nil {
		t.Fatalf("registry.Load(parent): %v", err)
	}
	if len(parentRow.VoiceEngagementIDs) != 3 {
		t.Fatalf("parent %s VoiceEngagementIDs = %v, want 3", parentID, parentRow.VoiceEngagementIDs)
	}
	voices := parentRow.VoiceEngagementIDs

	for _, v := range voices {
		h.waitForState(t, v, registry.StateInvoking)
	}

	h.release(t, voices[0])
	winnerRow := h.waitForState(t, voices[0], registry.StateIdle)
	_ = winnerRow
	for _, v := range voices[1:] {
		h.fail(t, v)
		h.waitForAnyState(t, v, registry.StateError, registry.StateRetired)
	}

	finalParent := h.waitForState(t, parentID, registry.StateIdle)
	if finalParent.WinnerEngagementID == nil || *finalParent.WinnerEngagementID != voices[0] {
		t.Fatalf("parent %s WinnerEngagementID = %v, want %s (the only successful voice)", parentID, finalParent.WinnerEngagementID, voices[0])
	}
	if finalParent.GateSource == nil || *finalParent.GateSource != "single-success" {
		t.Fatalf("parent %s GateSource = %v, want single-success (no ClaudeJudge call must have happened)", parentID, finalParent.GateSource)
	}

	parentTypes := eventTypesFor(t, h.logDir, parentID)
	if len(parentTypes) == 0 || parentTypes[0] != string(pevent.EngagementStarted) {
		t.Fatalf("parent %s event types = %v, want engagement_started first", parentID, parentTypes)
	}
}

func TestHireDetachVoices_CaptureLockedVoicePersistsFailure(t *testing.T) {
	h := newHireDetachHarness(t)

	parentID, _ := h.runDetachedHire(t, 2)
	parent, err := registry.Load(h.registryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if len(parent.VoiceEngagementIDs) != 2 {
		t.Fatalf("parent voices = %v, want two", parent.VoiceEngagementIDs)
	}
	lockedID, cleanID := parent.VoiceEngagementIDs[0], parent.VoiceEngagementIDs[1]
	lockedRow := h.waitForState(t, lockedID, registry.StateInvoking)
	if lockedRow.Workdir == nil {
		t.Fatalf("locked voice %s has no workdir: %+v", lockedID, lockedRow)
	}
	lockPath, err := plantDetachedStaleCaptureLock(*lockedRow.Workdir)
	if err != nil {
		t.Fatalf("plant stale lock in locked voice workdir: %v", err)
	}
	h.waitForState(t, cleanID, registry.StateInvoking)

	h.release(t, lockedID)
	h.release(t, cleanID)
	finalParent := h.waitForState(t, parentID, registry.StateIdle)
	if finalParent.WinnerEngagementID == nil || *finalParent.WinnerEngagementID != cleanID || finalParent.GateSource == nil || *finalParent.GateSource != "single-success" {
		t.Fatalf("parent result = %+v, want clean winner %s from single-success", finalParent, cleanID)
	}
	lockedEnv, err := envelope.ReadTurn(h.envelopeRoot, lockedID, 1)
	if err != nil {
		t.Fatalf("read locked worker envelope: %v", err)
	}
	if lockedEnv.Status != envelope.StatusError || lockedEnv.Error == nil || lockedEnv.Error.Code != "worktree_capture_failed" {
		t.Fatalf("locked worker envelope = %+v, want worktree capture error", lockedEnv)
	}
	for _, want := range []string{"stale index.lock " + lockPath, "predates seat start", "not removed"} {
		if !strings.Contains(lockedEnv.Error.Message, want) {
			t.Fatalf("locked worker reason %q does not contain %q", lockedEnv.Error.Message, want)
		}
	}
}

func TestHireDetachVoices_MidFanOutSpawnFailure(t *testing.T) {
	h := newHireDetachHarness(t)
	h.spawnFailAt = 2
	// Exactly ONE of the two really-spawned voices is released below,
	// mirroring TestHireDetachVoices_N3's own constraint: gate.Pick shells
	// out to a REAL `claude --print` the moment it sees two-or-more
	// successful candidates (opts.Judge is hardcoded to gate.ClaudeJudge{}
	// in runHire, with no fake seam), which this lane's zero-provider-calls
	// constraint forbids. Keeping exactly one success stays on gate.Pick's
	// "exactly one voice succeeded" branch, which never constructs or
	// calls the judge -- so the fan-out, the parent row, the election, and
	// the auto-terminalized voice are all still exercised for real.
	h.invokeTimeoutMS = 60000

	parentID, stderr := h.runDetachedHire(t, 3)
	if !strings.Contains(stderr, "could not start") {
		t.Fatalf("stderr = %q, want a per-voice spawn-failure message", stderr)
	}

	parentRow, err := registry.Load(h.registryRoot, parentID)
	if err != nil {
		t.Fatalf("registry.Load(parent): %v", err)
	}
	if len(parentRow.VoiceEngagementIDs) != 3 {
		t.Fatalf("parent %s VoiceEngagementIDs = %v, want 3 (minted before spawn)", parentID, parentRow.VoiceEngagementIDs)
	}
	voices := parentRow.VoiceEngagementIDs

	h.waitForState(t, voices[0], registry.StateInvoking)
	h.waitForState(t, voices[2], registry.StateInvoking)

	voice2Row := h.waitForState(t, voices[1], registry.StateError)
	if voice2Row.State != registry.StateError {
		t.Fatalf("voice2 %s State = %q, want error (auto-terminalized after spawn failure)", voices[1], voice2Row.State)
	}

	waitForEventType(t, h.logDir, voices[1], pevent.EngagementFailed)
	// Turn 0 is deliberately excluded from envelope.Turns/LoadLatest (a
	// pre-invoke stub is never "the latest real turn") -- the intended
	// read path for a stub is the event's own envelope_ref, exactly like
	// ask.go's pre-invoke refusal precedent this stub follows. Read it
	// directly with ReadTurn, the same way that path is meant to be read.
	stubEnv, err := envelope.ReadTurn(h.envelopeRoot, voices[1], 0)
	if err != nil {
		t.Fatalf("envelope.ReadTurn(voice2 stub, turn 0): %v", err)
	}
	if stubEnv.Turn != 0 || stubEnv.Status != envelope.StatusError || stubEnv.Error == nil {
		t.Fatalf("voice2 stub envelope = %+v, want turn=0 status=error with a non-nil Error", stubEnv)
	}

	h.release(t, voices[0])
	winnerRow := h.waitForState(t, voices[0], registry.StateIdle)
	_ = winnerRow
	h.fail(t, voices[2])
	h.waitForAnyState(t, voices[2], registry.StateError, registry.StateRetired)

	finalParent := h.waitForState(t, parentID, registry.StateIdle)
	if finalParent.WinnerEngagementID == nil || *finalParent.WinnerEngagementID != voices[0] {
		t.Fatalf("parent %s WinnerEngagementID = %v, want %s (the only successful voice)", parentID, finalParent.WinnerEngagementID, voices[0])
	}
	if finalParent.GateSource == nil || *finalParent.GateSource != "single-success" {
		t.Fatalf("parent %s GateSource = %v, want single-success (no ClaudeJudge call must have happened)", parentID, finalParent.GateSource)
	}

	waitForEventType(t, h.logDir, parentID, pevent.EngagementParentFinished)
}

func TestHireDetachVoices_AFailedJudgeIsExplainedByResult(t *testing.T) {
	h := newHireDetachHarness(t)
	h.invokeTimeoutMS = 60000
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho judge-is-down >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	parentID, _ := h.runDetachedHire(t, 2)
	parent, err := registry.Load(h.registryRoot, parentID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range parent.VoiceEngagementIDs {
		h.waitForState(t, id, registry.StateInvoking)
	}
	for _, id := range parent.VoiceEngagementIDs {
		h.release(t, id)
	}
	h.waitForState(t, parentID, registry.StateError)

	t.Setenv("PEER_REGISTRY_ROOT", h.registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", h.envelopeRoot)
	want := append([]string{"judge-is-down", "peer hire land <id> --preview"}, parent.VoiceEngagementIDs...)
	var got string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		dir := t.TempDir()
		stdout, stderr := withFakeStdio(t, dir, "")
		code := runResult([]string{parentID}, stdout, stderr)
		stdout.Close()
		stderr.Close()
		got = readFile(t, filepath.Join(dir, "stderr"))
		if code == exitTransactionError && containsAll(got, want...) {
			return
		}
	}
	t.Fatalf("peer result does not explain the failure, want %q:\n%s", want, got)
}

func TestHireDetachVoices_StatusSaysWhenEveryCopyFailed(t *testing.T) {
	h := newHireDetachHarness(t)
	parentID, _ := h.runDetachedHire(t, 2)
	parent, err := registry.Load(h.registryRoot, parentID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range parent.VoiceEngagementIDs {
		h.waitForState(t, id, registry.StateInvoking)
		h.fail(t, id)
	}
	parent = h.waitForState(t, parentID, registry.StateError)
	if parent.WinnerEngagementID != nil || parent.GateSource != nil {
		t.Fatalf("a hire that no copy finished names a winner: %+v", parent)
	}

	t.Setenv("PEER_REGISTRY_ROOT", h.registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", h.envelopeRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", h.logDir)
	for _, args := range [][]string{{"status", parentID}, {"status", "--all"}, {"wait", parentID, "--timeout", "5s"}} {
		stdout, stderr := newTestOutput(t), newTestOutput(t)
		run(args, stdout, stderr)
		got := readTestFile(t, stdout)
		if !strings.Contains(got, "every copy failed") || strings.Contains(got, "  done  ") {
			t.Errorf("peer %s:\n%s", args[0], got)
		}
	}

	for _, id := range parent.VoiceEngagementIDs {
		h.waitForState(t, id, registry.StateError)
	}
	want := append([]string{"no copy finished", "told to fail by the test", "peer hire kill " + parentID + " --remove-worktrees"}, parent.VoiceEngagementIDs...)
	for _, args := range [][]string{{"result", parentID, "--json"}, {"result", "--json", parentID, "--max-bytes", "1000"}} {
		stdout, stderr := newTestOutput(t), newTestOutput(t)
		if code := run(args, stdout, stderr); code != exitProviderFailed {
			t.Fatalf("exit code %d, want %d", code, exitProviderFailed)
		}
		var out askCLIError
		if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &out); err != nil {
			t.Fatal(err)
		}
		if out.Kind != "cli_error" || out.EngagementID != parentID || !containsAll(out.Error.Message, want...) {
			t.Fatalf("peer result --json does not explain the failure: %+v", out)
		}
		if text := readTestFile(t, stderr); !containsAll(text, want...) {
			t.Fatalf("peer result does not explain the failure: %s", text)
		}
	}
	stderr := newTestOutput(t)
	if code := run([]string{"hire", "land", parentID, "--preview"}, newTestOutput(t), newTestOutput(t)); code == exitOK {
		t.Fatal("offered to land a hire that no copy finished")
	}
	t.Setenv("PEER_ARCHIVE_ROOT", filepath.Join(h.root, "archive"))
	t.Chdir(h.repoRoot)
	if code := run([]string{"hire", "kill", parentID, "--remove-worktrees"}, newTestOutput(t), stderr); code != exitOK {
		t.Fatalf("exit code %d: %s", code, readTestFile(t, stderr))
	}
	for _, id := range parent.VoiceEngagementIDs {
		row, err := registry.Load(h.registryRoot, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(*row.Workdir); !os.IsNotExist(err) {
			t.Fatalf("%s is still there: %v", *row.Workdir, err)
		}
	}
}
