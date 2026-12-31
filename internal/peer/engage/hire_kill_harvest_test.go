// hire_kill_harvest_test.go covers KILL and HARVEST's own behavior; the
// CLI-layer end-to-end coverage lives in
// cmd/peer/hire_detach_voices_e2e_test.go.
package engage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func writeTestLease(t *testing.T, dir, id string, pid int) {
	t.Helper()
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("hostname: %v", err)
	}
	l := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       id,
		Pid:                pid,
		Host:               host,
		ClockSource:        "test",
		RenewedAt:          time.Now().UTC().Format(time.RFC3339),
		LeaseExpiresAt:     time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		LeaseTTLSeconds:    3600,
		RenewalCount:       1,
	}
	data, err := json.Marshal(&l)
	if err != nil {
		t.Fatalf("marshal lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write lease: %v", err)
	}
}

func newTestEvents(t *testing.T, opts HireOptions) *pevent.Writer {
	t.Helper()
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	return events
}

func TestKillParentHire_TerminatesLiveVoicesIdempotently(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)

	beadID := "bead-1"
	parentID := mintTestParent(t, opts, beadID, 2)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	v2 := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1, v2})
	writeTestLease(t, opts.RegistryRoot, v2, 999999)

	result, err := KillParentHire(context.Background(), opts, events, parentID, false)
	if err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if result.Outcome != "error" || result.NoOp {
		t.Fatalf("expected outcome=error NoOp=false, got %+v", result)
	}
	if len(result.VoicesKilled) != 2 {
		t.Fatalf("expected both voices killed, got %+v", result.VoicesKilled)
	}
	if len(result.Voices) != 2 {
		t.Fatalf("expected a reported disposition for both voices, got %+v", result.Voices)
	}
	for _, voice := range result.Voices {
		if voice.StateBefore != string(registry.StateInvoking) || voice.StateAfter != string(registry.StateError) {
			t.Fatalf("N-voice state report = %+v, want invoking->error", voice)
		}
	}

	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateError {
		t.Fatalf("expected parent state error, got %q", parent.State)
	}
	for _, id := range []string{v1, v2} {
		v, err := registry.Load(opts.RegistryRoot, id)
		if err != nil {
			t.Fatalf("load voice %s: %v", id, err)
		}
		if v.State != registry.StateError {
			t.Fatalf("voice %s state = %q, want error", id, v.State)
		}
		if _, err := os.Stat(filepath.Join(opts.RegistryRoot, id+".lease.json")); err == nil {
			t.Fatalf("voice %s lease file still present after kill", id)
		}
		types := eventTypesForTest(t, opts.LogDir, id)
		if !containsType(types, string(pevent.EngagementFailed)) {
			t.Fatalf("voice %s event types = %v, want engagement_failed", id, types)
		}
	}
	parentTypes := eventTypesForTest(t, opts.LogDir, parentID)
	if !containsType(parentTypes, string(pevent.EngagementParentFinished)) {
		t.Fatalf("parent event types = %v, want engagement_parent_finished", parentTypes)
	}
	if len(runner.released) != 1 {
		t.Fatalf("expected exactly 1 bead release, got %d: %v", len(runner.released), runner.released)
	}

	before, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent before second kill: %v", err)
	}
	beforeJSON, _ := json.Marshal(before)

	result2, err := KillParentHire(context.Background(), opts, events, parentID, false)
	if err != nil {
		t.Fatalf("second KillParentHire: %v", err)
	}
	if !result2.NoOp {
		t.Fatalf("expected second kill to be a no-op, got %+v", result2)
	}
	after, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent after second kill: %v", err)
	}
	afterJSON, _ := json.Marshal(after)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("second kill wrote to the parent row:\nbefore: %s\nafter:  %s", beforeJSON, afterJSON)
	}
	if len(runner.released) != 1 {
		t.Fatalf("second kill must not release the bead again, got %d releases: %v", len(runner.released), runner.released)
	}
}

func TestKillParentHire_ParentlessVoiceSignalsLiveWorker(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	voiceID := result.Voices[0].EngagementID
	if _, err := registry.Update(opts.RegistryRoot, voiceID, func(row *registry.Row) error {
		row.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("make parentless voice live: %v", err)
	}

	marked := filepath.Join(t.TempDir(), "signalled")
	var worker *exec.Cmd
	if runtime.GOOS == "windows" {
		worker = exec.Command(os.Args[0], "-test.run=^TestKillParentHireWorkerProcess$")
		worker.Env = append(os.Environ(), "PEER_TEST_HIRE_KILL_WORKER=1")
	} else {
		worker = exec.Command("sh", "-c", "trap 'printf term > \"$1\"; exit 0' TERM; while :; do sleep 1; done", "sh", marked)
	}
	if err := worker.Start(); err != nil {
		t.Fatalf("start fake worker: %v", err)
	}
	t.Cleanup(func() {
		_ = worker.Process.Kill()
		_ = worker.Wait()
	})
	writeTestLease(t, opts.RegistryRoot, voiceID, worker.Process.Pid)

	killResult, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), voiceID, false)
	if err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if len(killResult.Voices) != 1 || !killResult.Voices[0].Signalled || killResult.Voices[0].StateBefore != string(registry.StateInvoking) || killResult.Voices[0].StateAfter != string(registry.StateError) {
		t.Fatalf("parentless kill report = %+v", killResult)
	}
	if runtime.GOOS == "windows" {
		done := make(chan error, 1)
		go func() { done <- worker.Wait() }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("Windows worker exited cleanly; want TerminateProcess result")
			}
			return
		case <-time.After(3 * time.Second):
			t.Fatalf("fake worker %d was not terminated by the Windows lease signal", worker.Process.Pid)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marked); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("fake worker %d was not sent SIGTERM; marker %s was never written", worker.Process.Pid, marked)
}

func TestKillParentHireWorkerProcess(t *testing.T) {
	if os.Getenv("PEER_TEST_HIRE_KILL_WORKER") != "1" {
		return
	}
	time.Sleep(time.Hour)
}

func TestKillParentHire_TerminalVoiceArchivesThenRemovesWorktree(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	parentID := mintTestParent(t, opts, "bead-1", 1)
	voiceID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
	voice, err := registry.Load(opts.RegistryRoot, voiceID)
	if err != nil {
		t.Fatalf("load voice: %v", err)
	}
	finishedCommit := commitInWorktree(t, *voice.Workdir, "finished.txt")
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(row *registry.Row) error {
		row.State = registry.StateError
		return nil
	}); err != nil {
		t.Fatalf("make parent terminal: %v", err)
	}

	first, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
	if err != nil {
		t.Fatalf("first KillParentHire: %v", err)
	}
	if !first.NoOp {
		t.Fatalf("terminal hire kill should report no-op, got %+v", first)
	}
	if len(first.Voices) != 1 || !first.Voices[0].Worktree.Removed || first.Voices[0].Worktree.ArchivedAt == nil {
		t.Fatalf("terminal worktree disposition = %+v", first.Voices)
	}
	if _, err := os.Stat(*voice.Workdir); !os.IsNotExist(err) {
		t.Fatalf("terminal voice worktree still exists after --remove-worktrees: %v", err)
	}
	bundle := archiveBundleForVoice(t, opts.ArchiveRoot, voiceID)
	assertArchiveContainsCommit(t, repoRoot, bundle, finishedCommit)
	if got := gitOutputForHarvest(t, repoRoot, "rev-parse", "--verify", "refs/heads/"+worktree.BranchName(voice.Seat, voiceID)); got != finishedCommit {
		t.Fatalf("checkout removal deleted voice branch: got %s want %s", got, finishedCommit)
	}
	firstArchivedAt := *first.Voices[0].Worktree.ArchivedAt

	second, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
	if err != nil {
		t.Fatalf("replay KillParentHire: %v", err)
	}
	if !second.NoOp {
		t.Fatalf("replay of abandoned hire should be a no-op, got %+v", second)
	}
	if len(second.Voices) != 1 || !second.Voices[0].Worktree.AlreadyGone {
		t.Fatalf("replay did not report the already-gone worktree: %+v", second.Voices)
	}
	if second.Voices[0].Worktree.ArchivedAt != nil || firstArchivedAt == "" {
		t.Fatalf("already-gone replay fabricated a new archive timestamp: first=%q replay=%v", firstArchivedAt, second.Voices[0].Worktree.ArchivedAt)
	}
}

func TestKillParentHire_DirtyTerminalVoiceIsArchivedAndPreserved(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	parentID := mintTestParent(t, opts, "bead-1", 1)
	voiceID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
	voice, err := registry.Load(opts.RegistryRoot, voiceID)
	if err != nil {
		t.Fatalf("load voice: %v", err)
	}
	commitInWorktree(t, *voice.Workdir, "unique.txt")
	if err := os.WriteFile(filepath.Join(*voice.Workdir, "dirty.txt"), []byte("preserve me\n"), 0o644); err != nil {
		t.Fatalf("make worktree dirty: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(row *registry.Row) error {
		row.State = registry.StateError
		return nil
	}); err != nil {
		t.Fatalf("make parent terminal: %v", err)
	}

	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
	if err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if len(result.Voices) != 1 || !result.Voices[0].Worktree.PreservedDirty || result.Voices[0].Worktree.ArchivedAt == nil {
		t.Fatalf("dirty worktree disposition = %+v", result.Voices)
	}
	if _, err := os.Stat(filepath.Join(*voice.Workdir, "dirty.txt")); err != nil {
		t.Fatalf("dirty terminal worktree was not preserved: %v", err)
	}
	bundle := archiveBundleForVoice(t, opts.ArchiveRoot, voiceID)
	if got, err := os.Stat(bundle); err != nil || got.Size() == 0 {
		t.Fatalf("dirty worktree archive is absent or empty: stat=%v err=%v", got, err)
	}
	firstArchiveAt := *result.Voices[0].Worktree.ArchivedAt
	entries, err := os.ReadDir(opts.ArchiveRoot)
	if err != nil {
		t.Fatalf("read archive root: %v", err)
	}
	replay, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
	if err != nil {
		t.Fatalf("replay dirty KillParentHire: %v", err)
	}
	if len(replay.Voices) != 1 || !replay.Voices[0].Worktree.PreservedDirty || replay.Voices[0].Worktree.ArchivedAt == nil || *replay.Voices[0].Worktree.ArchivedAt != firstArchiveAt {
		t.Fatalf("dirty replay changed archive disposition: first=%+v replay=%+v", result.Voices, replay.Voices)
	}
	afterEntries, err := os.ReadDir(opts.ArchiveRoot)
	if err != nil || len(afterEntries) != len(entries) {
		t.Fatalf("dirty replay created another archive: before=%d after=%d err=%v", len(entries), len(afterEntries), err)
	}
}

func TestKillParentHire_VoiceIDMutatesResolvedParent(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parentID := mintTestParent(t, opts, "bead-voice-alias", 2)
	first := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	second := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{first, second})

	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), first, false)
	if err != nil {
		t.Fatalf("KillParentHire through voice ID: %v", err)
	}
	if result.ParentEngagementID != parentID || result.Outcome != "error" || len(result.VoicesKilled) != 2 {
		t.Fatalf("voice-id kill did not resolve and finish parent: %+v", result)
	}
	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil || parent.State != registry.StateError {
		t.Fatalf("resolved parent was not terminalized: parent=%+v err=%v", parent, err)
	}
}

func TestKillParentHire_TerminalParentDoesNotRemoveLiveVoiceWorktree(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parentID := mintTestParent(t, opts, "bead-live-child", 1)
	voiceID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
	voice, err := registry.Load(opts.RegistryRoot, voiceID)
	if err != nil {
		t.Fatalf("load voice: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(row *registry.Row) error {
		row.State = registry.StateError
		return nil
	}); err != nil {
		t.Fatalf("terminalize parent: %v", err)
	}

	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
	if err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if !result.NoOp || len(result.Voices) != 1 || result.Voices[0].StateAfter != string(registry.StateInvoking) || result.Voices[0].Worktree.Removed {
		t.Fatalf("terminal parent live-child disposition = %+v", result)
	}
	if _, err := os.Stat(*voice.Workdir); err != nil {
		t.Fatalf("live voice worktree was removed: %v", err)
	}
	if !strings.Contains(strings.Join(result.Warnings, "\n"), "still invoking") {
		t.Fatalf("live voice was not reported: %v", result.Warnings)
	}
}

func TestKillParentHire_MissingVoiceDoesNotBlockOtherVoices(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parentID := mintTestParent(t, opts, "bead-missing-child", 2)
	live := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	missing := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{live, missing})
	if err := os.Remove(filepath.Join(opts.RegistryRoot, missing+".json")); err != nil {
		t.Fatalf("remove fixture voice: %v", err)
	}

	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, false)
	if err != nil {
		t.Fatalf("KillParentHire with missing sibling: %v", err)
	}
	row, err := registry.Load(opts.RegistryRoot, live)
	if err != nil || row.State != registry.StateError {
		t.Fatalf("loadable sibling was not retired: row=%+v err=%v", row, err)
	}
	if !strings.Contains(strings.Join(result.Warnings, "\n"), missing) {
		t.Fatalf("missing sibling absent from warnings: %+v", result)
	}
	if len(result.Voices) != 2 {
		t.Fatalf("missing sibling absent from report: %+v", result.Voices)
	}
}

func TestKillParentHire_DoesNotRemoveWorktreeWhenLeaseCannotBeSignalled(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parentID := mintTestParent(t, opts, "bead-foreign-lease", 1)
	voiceID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
	voice, err := registry.Load(opts.RegistryRoot, voiceID)
	if err != nil {
		t.Fatalf("load voice: %v", err)
	}
	writeTestLease(t, opts.RegistryRoot, voiceID, 999999)
	leasePath := filepath.Join(opts.RegistryRoot, voiceID+".lease.json")
	data, err := os.ReadFile(leasePath)
	if err != nil {
		t.Fatalf("read lease: %v", err)
	}
	var lease supervisor.Lease
	if err := json.Unmarshal(data, &lease); err != nil {
		t.Fatalf("decode lease: %v", err)
	}
	lease.Host = "another-host"
	data, err = json.Marshal(&lease)
	if err != nil {
		t.Fatalf("encode foreign lease: %v", err)
	}
	if err := os.WriteFile(leasePath, data, 0o644); err != nil {
		t.Fatalf("write foreign lease: %v", err)
	}

	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
	if err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if len(result.Voices) != 1 || result.Voices[0].Signalled || result.Voices[0].Worktree.Removed || result.Voices[0].Worktree.ArchivedAt != nil {
		t.Fatalf("unconfirmed signal permitted worktree removal: %+v", result)
	}
	if _, err := os.Stat(*voice.Workdir); err != nil {
		t.Fatalf("worktree removed after unconfirmed signal: %v", err)
	}
}

func TestKillParentHire_LiveAndParentlessDirtyWorktreesArePreserved(t *testing.T) {
	t.Run("parented", func(t *testing.T) {
		opts := testHireOpts(t, gitTestRepo(t))
		parentID := mintTestParent(t, opts, "bead-live-dirty", 1)
		voiceID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateInvoking)
		setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
		voice, err := registry.Load(opts.RegistryRoot, voiceID)
		if err != nil {
			t.Fatalf("load voice: %v", err)
		}
		if err := os.WriteFile(filepath.Join(*voice.Workdir, "dirty-live.txt"), []byte("keep\n"), 0o644); err != nil {
			t.Fatalf("dirty worktree: %v", err)
		}
		result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
		if err != nil || len(result.Voices) != 1 || !result.Voices[0].Worktree.PreservedDirty {
			t.Fatalf("live dirty kill = %+v err=%v", result, err)
		}
		if _, err := os.Stat(filepath.Join(*voice.Workdir, "dirty-live.txt")); err != nil {
			t.Fatalf("live dirty worktree was removed: %v", err)
		}
	})
	t.Run("parentless", func(t *testing.T) {
		opts := testHireOpts(t, gitTestRepo(t))
		minted, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
		if err != nil {
			t.Fatalf("Hire: %v", err)
		}
		voiceID := minted.Voices[0].EngagementID
		voice, err := registry.Load(opts.RegistryRoot, voiceID)
		if err != nil {
			t.Fatalf("load voice: %v", err)
		}
		if _, err := registry.Update(opts.RegistryRoot, voiceID, func(row *registry.Row) error {
			row.State = registry.StateInvoking
			return nil
		}); err != nil {
			t.Fatalf("make parentless voice live: %v", err)
		}
		if err := os.WriteFile(filepath.Join(*voice.Workdir, "dirty-parentless.txt"), []byte("keep\n"), 0o644); err != nil {
			t.Fatalf("dirty worktree: %v", err)
		}
		result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), voiceID, true)
		if err != nil || len(result.Voices) != 1 || !result.Voices[0].Worktree.PreservedDirty {
			t.Fatalf("parentless dirty kill = %+v err=%v", result, err)
		}
		if _, err := os.Stat(filepath.Join(*voice.Workdir, "dirty-parentless.txt")); err != nil {
			t.Fatalf("parentless dirty worktree was removed: %v", err)
		}
	})
}

func TestKillParentHire_RemoveCheckoutDoesNotDependOnKnownBase(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.BaseRef = "refs/heads/does-not-exist"
	parentID := mintTestParent(t, opts, "bead-unknown-base", 1)
	voiceID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{voiceID})
	voice, err := registry.Load(opts.RegistryRoot, voiceID)
	if err != nil {
		t.Fatalf("load voice: %v", err)
	}
	commit := commitInWorktree(t, *voice.Workdir, "kept-branch.txt")
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(row *registry.Row) error {
		row.State = registry.StateError
		return nil
	}); err != nil {
		t.Fatalf("terminalize parent: %v", err)
	}

	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
	if err != nil || len(result.Voices) != 1 || !result.Voices[0].Worktree.Removed {
		t.Fatalf("unknown-base checkout removal = %+v err=%v", result, err)
	}
	if got := gitOutputForHarvest(t, opts.RepoRoot, "rev-parse", "--verify", "refs/heads/"+worktree.BranchName(voice.Seat, voiceID)); got != commit {
		t.Fatalf("unknown base lost voice branch: got %s want %s", got, commit)
	}
}

func TestKillParentHire_RefusesParentlessNonHireRow(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	minted, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	id := minted.Voices[0].EngagementID
	if _, err := registry.Update(opts.RegistryRoot, id, func(row *registry.Row) error {
		row.Verb = "ask"
		row.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("make non-hire row: %v", err)
	}
	if _, err := registry.TrustAll(opts.RegistryRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), id, false); err == nil || !strings.Contains(err.Error(), "not hire") {
		t.Fatalf("non-hire parentless kill error = %v", err)
	}
	row, err := registry.Load(opts.RegistryRoot, id)
	if err != nil || row.State != registry.StateInvoking {
		t.Fatalf("non-hire row was mutated: row=%+v err=%v", row, err)
	}
}

func TestKillParentHire_ElectionKeepsWinnerBranchWhenRemovingCheckouts(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parentID := mintTestParent(t, opts, "bead-winner-branch", 2)
	winnerID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateIdle)
	loserID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{winnerID, loserID})
	winner, err := registry.Load(opts.RegistryRoot, winnerID)
	if err != nil {
		t.Fatalf("load winner: %v", err)
	}
	winnerCommit := commitInWorktree(t, *winner.Workdir, "winner.txt")
	writeTestEnvelope(t, opts.EnvelopeRoot, winnerID, 1, envelope.StatusSuccess, "winner")
	writeTestEnvelope(t, opts.EnvelopeRoot, loserID, 1, envelope.StatusError, "")

	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), parentID, true)
	if err != nil || result.Outcome != "idle" {
		t.Fatalf("KillParentHire election = %+v err=%v", result, err)
	}
	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil || parent.WinnerEngagementID == nil || *parent.WinnerEngagementID != winnerID {
		t.Fatalf("winner election = parent:%+v err=%v", parent, err)
	}
	if got := gitOutputForHarvest(t, opts.RepoRoot, "rev-parse", "--verify", "refs/heads/"+worktree.BranchName(winner.Seat, winnerID)); got != winnerCommit {
		t.Fatalf("winner branch deleted during abandon: got %s want %s", got, winnerCommit)
	}
}

func TestHarvestParentHire_ReadOnly_ReportsDeletedBranchAfterArchivedRemoval(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)

	parentID := mintTestParent(t, opts, "bead-1", 2)
	live := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	toKill := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{live, toKill})

	toKillRow, err := registry.Load(opts.RegistryRoot, toKill)
	if err != nil {
		t.Fatalf("load toKill: %v", err)
	}
	commitInWorktree(t, *toKillRow.Workdir, "file-a.txt")
	commitInWorktree(t, *toKillRow.Workdir, "file-b.txt")

	before, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent before: %v", err)
	}
	beforeJSON, _ := json.Marshal(before)
	beforeLive, err := registry.Load(opts.RegistryRoot, live)
	if err != nil {
		t.Fatalf("load live before: %v", err)
	}
	beforeLiveJSON, _ := json.Marshal(beforeLive)

	if _, err := HarvestParentHire(context.Background(), opts, parentID); err != nil {
		t.Fatalf("HarvestParentHire (pre-kill): %v", err)
	}

	after, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent after: %v", err)
	}
	afterJSON, _ := json.Marshal(after)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("HARVEST mutated the parent row:\nbefore: %s\nafter:  %s", beforeJSON, afterJSON)
	}
	afterLive, err := registry.Load(opts.RegistryRoot, live)
	if err != nil {
		t.Fatalf("load live after: %v", err)
	}
	afterLiveJSON, _ := json.Marshal(afterLive)
	if string(beforeLiveJSON) != string(afterLiveJSON) {
		t.Fatalf("HARVEST mutated a voice row:\nbefore: %s\nafter:  %s", beforeLiveJSON, afterLiveJSON)
	}

	kill, err := KillParentHire(context.Background(), opts, events, parentID, true)
	if err != nil {
		t.Fatalf("KillParentHire --remove-worktrees: %v", err)
	}
	var disposition *KillVoiceResult
	for i := range kill.Voices {
		if kill.Voices[i].EngagementID == toKill {
			disposition = &kill.Voices[i]
		}
	}
	if disposition == nil || !disposition.Worktree.Removed || disposition.Worktree.ArchivedAt == nil {
		t.Fatalf("worktree removal did not carry an archive-backed disposition: %+v", kill.Voices)
	}
	result, err := HarvestParentHire(context.Background(), opts, parentID)
	if err != nil {
		t.Fatalf("HarvestParentHire (post-kill): %v", err)
	}
	var toKillHarvest *HarvestVoice
	for i := range result.Voices {
		if result.Voices[i].EngagementID == toKill {
			toKillHarvest = &result.Voices[i]
		}
	}
	if toKillHarvest == nil {
		t.Fatalf("harvest result missing voice %s: %+v", toKill, result.Voices)
	}
	if !toKillHarvest.WorktreeMissing {
		t.Fatalf("expected worktree_missing=true after --remove-worktrees, got %+v", toKillHarvest)
	}
	if toKillHarvest.CommitsAheadOfBase == nil || *toKillHarvest.CommitsAheadOfBase != 2 || toKillHarvest.Diffstat == nil || toKillHarvest.Diffstat.Files != 2 || toKillHarvest.Error != nil {
		t.Fatalf("checkout removal lost or hid the voice branch from harvest: %+v", toKillHarvest)
	}
}

func TestHarvestParentHire_ParentlessVoiceIsOneVoiceFamily(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	voiceID := result.Voices[0].EngagementID

	harvest, err := HarvestParentHire(context.Background(), opts, voiceID)
	if err != nil {
		t.Fatalf("HarvestParentHire: %v", err)
	}
	if harvest.ParentEngagementID != voiceID {
		t.Fatalf("family id = %q, want parentless voice %q", harvest.ParentEngagementID, voiceID)
	}
	if harvest.FamilyEngagementID != voiceID || harvest.FamilyKind != "single_voice" {
		t.Fatalf("single voice family fields = id %q kind %q", harvest.FamilyEngagementID, harvest.FamilyKind)
	}
	if len(harvest.Voices) != 1 || harvest.Voices[0].EngagementID != voiceID {
		t.Fatalf("one-voice harvest omitted its parentless voice: %+v", harvest.Voices)
	}
}

func TestResolveHireFamily_ResolvesParentFromVoice(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parentID := mintTestParent(t, opts, "bead-family", 2)
	first := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	second := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{first, second})

	parent, voices, err := ResolveHireFamily(opts.RegistryRoot, second)
	if err != nil {
		t.Fatalf("ResolveHireFamily: %v", err)
	}
	if parent == nil || parent.EngagementID != parentID {
		t.Fatalf("parent = %+v, want %s", parent, parentID)
	}
	if len(voices) != 2 || voices[0].EngagementID != first || voices[1].EngagementID != second {
		t.Fatalf("voices = %+v", voices)
	}
	gateSource := "judge"
	if _, err := registry.Update(opts.RegistryRoot, parentID, func(row *registry.Row) error {
		row.WinnerEngagementID = &first
		row.GateSource = &gateSource
		return nil
	}); err != nil {
		t.Fatalf("record election: %v", err)
	}
	harvest, err := HarvestParentHire(context.Background(), opts, second)
	if err != nil {
		t.Fatalf("HarvestParentHire: %v", err)
	}
	if harvest.FamilyEngagementID != parentID || harvest.FamilyKind != "parent" {
		t.Fatalf("parent family fields = id %q kind %q", harvest.FamilyEngagementID, harvest.FamilyKind)
	}
	if harvest.BeadID == nil || *harvest.BeadID != "bead-family" || harvest.WinnerEngagementID == nil || *harvest.WinnerEngagementID != first || harvest.GateSource == nil || *harvest.GateSource != gateSource {
		t.Fatalf("family enrichment missing: %+v", harvest)
	}
}

func TestHarvestParentHire_RecordedBaseSurvivesMovedHead(t *testing.T) {
	for _, tc := range []struct {
		name         string
		clearRowBase bool
	}{
		{name: "MCP row and admission both retain base_commit"},
		{name: "legacy MCP row keeps admission base_commit", clearRowBase: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot := gitTestRepo(t)
			opts := testHireOpts(t, repoRoot)
			result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
			if err != nil {
				t.Fatalf("Hire: %v", err)
			}
			voiceID := result.Voices[0].EngagementID
			base := gitOutputForHarvest(t, repoRoot, "rev-parse", "HEAD")
			commitInWorktree(t, result.Voices[0].Workdir, "recorded-base.txt")
			row, err := registry.Load(opts.RegistryRoot, voiceID)
			if err != nil {
				t.Fatalf("load voice: %v", err)
			}
			index := 0
			admission := registry.MCPAdmission{
				Origin:     "mcp_hire",
				RowRole:    "voice",
				VoiceIndex: &index,
				Grant: admissionrecord.PlanGrant{
					GrantVersion:  1,
					PlanID:        voiceID,
					Kind:          admissionrecord.KindHire,
					AdmittedAt:    row.CreatedAt,
					Mode:          "enforced",
					Limit:         24,
					WindowSeconds: 3600,
					CountBefore:   0,
					CountAfter:    1,
					CountUnit:     admissionrecord.CountUnit,
					PoolScope:     admissionrecord.PoolScope,
					ChargedUnits:  1,
					Slots:         []admissionrecord.Slot{{ID: voiceID, Role: "voice_0"}},
				},
				Execution: registry.MCPExecution{RepositoryRoot: repoRoot, BaseRef: "HEAD", BaseCommit: base, ArchiveRoot: opts.ArchiveRoot},
			}
			stored, err := registry.WithMCPAdmission(row, admission)
			if err != nil {
				t.Fatalf("attach MCP admission: %v", err)
			}
			if tc.clearRowBase {
				stored.BaseCommit = ""
			}
			opts.RegistryRoot = filepath.Join(t.TempDir(), "registry")
			if err := registry.Create(opts.RegistryRoot, stored); err != nil {
				t.Fatalf("create MCP voice: %v", err)
			}
			branch := worktree.BranchName("codex", voiceID)
			gitOutputForHarvest(t, repoRoot, "merge", "--ff-only", "refs/heads/"+branch)

			opts.RepoRoot = t.TempDir()
			harvest, err := HarvestParentHire(context.Background(), opts, voiceID)
			if err != nil {
				t.Fatalf("HarvestParentHire: %v", err)
			}
			if harvest.BaseSource != "recorded" || harvest.BaseRef != "HEAD" || harvest.BaseOID == nil || *harvest.BaseOID != base {
				t.Fatalf("recorded base was not reported: %+v", harvest)
			}
			voice := harvest.Voices[0]
			if voice.CommitsAheadOfBase == nil || *voice.CommitsAheadOfBase != 1 {
				t.Fatalf("recorded base count changed after its branch moved: %+v", voice)
			}
			if voice.Diffstat == nil || voice.Diffstat.Files != 1 || voice.Diffstat.Insertions != 1 || voice.Diffstat.Deletions != 0 {
				t.Fatalf("harvest observed moved HEAD instead of recorded base: %+v", voice)
			}
		})
	}
}

func TestHarvestBase_RejectsMalformedAndMismatchedRecordedCustody(t *testing.T) {
	t.Run("resolvable abbreviated row base_commit", func(t *testing.T) {
		repoRoot := gitTestRepo(t)
		fullOID := gitOutputForHarvest(t, repoRoot, "rev-parse", "HEAD")
		base := harvestBase(context.Background(), HireOptions{RepoRoot: repoRoot}, &registry.Row{BaseCommit: fullOID[:12]})
		if base.Err == nil || base.OID != nil || base.Source != "recorded" || !strings.Contains(base.Err.Error(), "invalid recorded base_commit") {
			t.Fatalf("malformed base_commit fell through instead of failing closed: %+v", base)
		}
	})

	t.Run("row and MCP admission disagree", func(t *testing.T) {
		repoRoot := gitTestRepo(t)
		opts := testHireOpts(t, repoRoot)
		result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
		if err != nil {
			t.Fatalf("Hire: %v", err)
		}
		row, err := registry.Load(opts.RegistryRoot, result.Voices[0].EngagementID)
		if err != nil {
			t.Fatalf("load voice: %v", err)
		}
		base := row.BaseCommit
		index := 0
		admission := registry.MCPAdmission{
			Origin:     "mcp_hire",
			RowRole:    "voice",
			VoiceIndex: &index,
			Grant: admissionrecord.PlanGrant{
				GrantVersion: 1, PlanID: row.EngagementID, Kind: admissionrecord.KindHire, AdmittedAt: row.CreatedAt,
				Mode: "enforced", Limit: 24, WindowSeconds: 3600, CountAfter: 1,
				CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: 1,
				Slots: []admissionrecord.Slot{{ID: row.EngagementID, Role: "voice_0"}},
			},
			Execution: registry.MCPExecution{RepositoryRoot: repoRoot, BaseRef: "HEAD", BaseCommit: base, ArchiveRoot: opts.ArchiveRoot},
		}
		stored, err := registry.WithMCPAdmission(row, admission)
		if err != nil {
			t.Fatalf("attach MCP admission: %v", err)
		}
		commitInWorktree(t, repoRoot, "other-mcp-base.txt")
		stored.BaseCommit = gitOutputForHarvest(t, repoRoot, "rev-parse", "HEAD")
		got := harvestBase(context.Background(), opts, stored)
		if got.Err == nil || got.OID != nil || got.Source != "recorded" || !strings.Contains(got.Err.Error(), "does not match MCP admission") {
			t.Fatalf("mismatched base custody fell through instead of failing closed: %+v", got)
		}
	})
}

func TestHarvestBase_ExplicitCallerRefWinsRecordedBase(t *testing.T) {
	repoRoot := gitTestRepo(t)
	recorded := gitOutputForHarvest(t, repoRoot, "rev-parse", "HEAD")
	commitInWorktree(t, repoRoot, "caller-selected-base.txt")
	want := gitOutputForHarvest(t, repoRoot, "rev-parse", "HEAD")
	got := harvestBase(context.Background(), HireOptions{RepoRoot: repoRoot, BaseRef: "HEAD"}, &registry.Row{BaseCommit: recorded})
	if got.Err != nil || got.OID == nil || *got.OID != want || got.Ref != "HEAD" || got.Source != "caller" {
		t.Fatalf("caller base ref did not override recorded base: %+v; want %s", got, want)
	}
}

func TestHarvestParentHire_GitFailureIsPerVoiceAndCountIsUnknown(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	opts.RepoRoot = t.TempDir()
	harvest, err := HarvestParentHire(context.Background(), opts, result.Voices[0].EngagementID)
	if err != nil {
		t.Fatalf("HarvestParentHire: %v", err)
	}
	voice := harvest.Voices[0]
	if !harvest.Errors || voice.CommitsAheadOfBase != nil || voice.HeadOID != nil || voice.Diffstat != nil || voice.Error == nil || voice.Error.Operation != "git" || !strings.Contains(voice.Error.Message, "fatal:") {
		t.Fatalf("git failure was presented as successful observation: harvest=%+v voice=%+v", harvest, voice)
	}
}

func TestHarvestParentHire_VoiceGitFailureSetsTheFamilyFlag(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	voiceID := result.Voices[0].EngagementID
	gitOutputForHarvest(t, opts.RepoRoot, "update-ref", "-d", "refs/heads/"+worktree.BranchName("codex", voiceID))
	harvest, err := HarvestParentHire(context.Background(), opts, voiceID)
	if err != nil {
		t.Fatalf("HarvestParentHire: %v", err)
	}
	if harvest.BaseOID == nil || harvest.Voices[0].Error == nil || !harvest.Errors {
		t.Fatalf("a voice's git failure did not set the family error flag: harvest=%+v voice=%+v", harvest, harvest.Voices[0])
	}
}

func TestHarvestParentHire_BaseResolutionFailureIsReported(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	opts.RepoRoot = filepath.Join(t.TempDir(), "not-a-repository")
	harvest, err := HarvestParentHire(context.Background(), opts, result.Voices[0].EngagementID)
	if err != nil {
		t.Fatalf("HarvestParentHire: %v", err)
	}
	if !harvest.Errors || harvest.BaseError == nil || !strings.Contains(harvest.BaseError.Message, "fatal:") {
		t.Fatalf("base resolution failure was not surfaced: %+v", harvest)
	}
}

func TestHarvestParentHire_RefusesMoreVoicesThanTheWireContract(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	parentID := mintTestParent(t, opts, "bead-voices", maxHarvestVoices+1)
	voiceIDs := make([]string, 0, maxHarvestVoices+1)
	for range maxHarvestVoices + 1 {
		voiceIDs = append(voiceIDs, mintTerminalVoice(t, opts, parentID, registry.StateIdle))
	}
	setVoiceIDs(t, opts.RegistryRoot, parentID, voiceIDs)
	if _, err := HarvestParentHire(context.Background(), opts, parentID); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("over-limit family error = %v", err)
	}
}

func TestHarvestParentHire_DiffPageIsBoundedAndResumable(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	voiceID := result.Voices[0].EngagementID
	commitInWorktree(t, result.Voices[0].Workdir, "paged.txt")

	page, err := HarvestParentHireWithOptions(context.Background(), opts, voiceID, HarvestOptions{DiffVoice: voiceID, MaxBytes: 7})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if page.Diff == nil || !page.Diff.Truncated || page.Diff.NextOffset == nil || *page.Diff.NextOffset != 7 || page.Diff.ContentBase64 == "" || page.Diff.BaseOID == "" || page.Diff.HeadOID == "" {
		t.Fatalf("bounded first page = %+v", page.Diff)
	}

	expected := string(gitBytesForHarvest(t, opts.RepoRoot, "diff", "--no-ext-diff", "--no-textconv", "--format=", "--unified=3", page.Diff.BaseOID, page.Diff.HeadOID))
	var joined []byte
	for current, pages := page.Diff, 0; ; pages++ {
		if pages > 1000 {
			t.Fatal("diff page loop did not terminate")
		}
		data, decodeErr := base64.StdEncoding.DecodeString(current.ContentBase64)
		if decodeErr != nil {
			t.Fatalf("decode page %d: %v", pages, decodeErr)
		}
		joined = append(joined, data...)
		if !current.Truncated {
			if current.NextOffset != nil {
				t.Fatalf("complete page has continuation: %+v", current)
			}
			break
		}
		if current.NextOffset == nil {
			t.Fatalf("truncated page has no continuation: %+v", current)
		}
		next, nextErr := HarvestParentHireWithOptions(context.Background(), opts, voiceID, HarvestOptions{DiffVoice: voiceID, MaxBytes: 7, Offset: *current.NextOffset})
		if nextErr != nil || next.Diff == nil {
			t.Fatalf("resume page: result=%+v err=%v", next, nextErr)
		}
		if next.Diff.BaseOID != page.Diff.BaseOID || next.Diff.HeadOID != page.Diff.HeadOID {
			t.Fatalf("resumed page changed snapshot: first=%+v next=%+v", page.Diff, next.Diff)
		}
		current = next.Diff
	}
	if string(joined) != expected {
		t.Fatalf("joined diff pages differ from the full pinned diff:\ngot:  %q\nwant: %q", joined, expected)
	}
	if _, err := HarvestParentHireWithOptions(context.Background(), opts, voiceID, HarvestOptions{DiffVoice: voiceID, MaxBytes: 7, Offset: len(expected) + 1}); err == nil || !strings.Contains(err.Error(), "past the end") {
		t.Fatalf("offset past end error = %v", err)
	}
}

func TestHarvestParentHire_DiffPageExposesChangedSnapshot(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	voiceID := result.Voices[0].EngagementID
	commitInWorktree(t, result.Voices[0].Workdir, "first-page.txt")
	first, err := HarvestParentHireWithOptions(context.Background(), opts, voiceID, HarvestOptions{DiffVoice: voiceID, MaxBytes: 7})
	if err != nil || first.Diff == nil || first.Diff.NextOffset == nil {
		t.Fatalf("first page = %+v err=%v", first, err)
	}
	commitInWorktree(t, result.Voices[0].Workdir, "moved-before-resume.txt")
	second, err := HarvestParentHireWithOptions(context.Background(), opts, voiceID, HarvestOptions{DiffVoice: voiceID, MaxBytes: 7, Offset: *first.Diff.NextOffset})
	if err != nil || second.Diff == nil {
		t.Fatalf("second page = %+v err=%v", second, err)
	}
	if first.Diff.BaseOID != second.Diff.BaseOID || first.Diff.HeadOID == second.Diff.HeadOID {
		t.Fatalf("page snapshot ids do not expose branch movement: first=%+v second=%+v", first.Diff, second.Diff)
	}
}

func TestResolveHireFamily_RejectsNonHireAndDoesNotInferParentFromFence(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	id := result.Voices[0].EngagementID
	if _, err := registry.Update(opts.RegistryRoot, id, func(row *registry.Row) error {
		row.FenceBasis = fence.BasisNoInvocation
		return nil
	}); err != nil {
		t.Fatalf("set no-invocation fence: %v", err)
	}
	parent, voices, err := ResolveHireFamily(opts.RegistryRoot, id)
	if err != nil || parent != nil || len(voices) != 1 || voices[0].EngagementID != id {
		t.Fatalf("no-invocation voice resolution = parent:%+v voices:%+v err:%v", parent, voices, err)
	}
	if _, err := registry.Update(opts.RegistryRoot, id, func(row *registry.Row) error {
		row.Verb = "ask"
		return nil
	}); err != nil {
		t.Fatalf("make non-hire row: %v", err)
	}
	if _, _, err := ResolveHireFamily(opts.RegistryRoot, id); err == nil || !strings.Contains(err.Error(), "not hire") {
		t.Fatalf("non-hire family resolution error = %v", err)
	}
}

func TestHarvestParentHire_DiffFailureIsFatal(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	result, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	opts.RepoRoot = filepath.Join(t.TempDir(), "not-a-repository")
	if _, err := HarvestParentHireWithOptions(context.Background(), opts, result.Voices[0].EngagementID, HarvestOptions{DiffVoice: result.Voices[0].EngagementID, MaxBytes: 16}); err == nil || !strings.Contains(err.Error(), "cannot page diff") {
		t.Fatalf("diff failure must fail harvest, got %v", err)
	}
}

func gitOutputForHarvest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(string(gitBytesForHarvest(t, dir, args...)))
}

func gitBytesForHarvest(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

func commitInWorktree(t *testing.T, workdir, filename string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(workdir, filename), []byte("content\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", filename, err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = workdir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("add", filename)
	run("commit", "-q", "-m", "add "+filename)
	return gitOutputForHarvest(t, workdir, "rev-parse", "HEAD")
}

func archiveBundleForVoice(t *testing.T, archiveRoot, voiceID string) string {
	t.Helper()
	bundles, err := filepath.Glob(filepath.Join(archiveRoot, voiceID+"-*.bundle"))
	if err != nil || len(bundles) != 1 {
		t.Fatalf("voice %s archive bundles = %v err=%v, want exactly one", voiceID, bundles, err)
	}
	return bundles[0]
}

func assertArchiveContainsCommit(t *testing.T, repoRoot, bundle, commit string) {
	t.Helper()
	listed := gitOutputForHarvest(t, repoRoot, "bundle", "list-heads", bundle)
	if !strings.Contains(listed, commit) {
		t.Fatalf("archive %s does not retain commit %s: %s", bundle, commit, listed)
	}
}

func TestKillParentHire_LosesMarkerRaceCleanly(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.BeadRunner = &titleRecordingBeadRunner{}
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)

	parentID := mintTestParent(t, opts, "bead-1", 1)
	winnerID := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{winnerID})
	writeTestEnvelope(t, opts.EnvelopeRoot, winnerID, 1, envelope.StatusSuccess, "winning text")

	claimed, err := claimElection(opts.RegistryRoot, parentID, winnerID)
	if err != nil {
		t.Fatalf("claimElection: %v", err)
	}
	if claimed.GateClaimedBy == nil || *claimed.GateClaimedBy != winnerID {
		t.Fatalf("claim marker not written: %+v", claimed.GateClaimedBy)
	}

	beforeKill, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent before losing kill: %v", err)
	}
	beforeKillJSON, _ := json.Marshal(beforeKill)

	_, err = KillParentHire(context.Background(), opts, events, parentID, false)
	if err == nil {
		t.Fatal("expected KillParentHire to lose the marker race and return an error")
	}
	if !errors.Is(err, errGateAlreadyClaimed) {
		t.Fatalf("expected errGateAlreadyClaimed in the chain, got %v", err)
	}

	afterKill, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent after losing kill: %v", err)
	}
	afterKillJSON, _ := json.Marshal(afterKill)
	if string(beforeKillJSON) != string(afterKillJSON) {
		t.Fatalf("a losing KILL wrote to the parent row:\nbefore: %s\nafter:  %s", beforeKillJSON, afterKillJSON)
	}

	result := &HireResult{BeadID: "bead-1", ArchivedLosers: map[string]*reaper.ArchiveLoserResult{}}
	if _, err := finishParentHire(context.Background(), opts, events, result, parentID); err != nil {
		t.Fatalf("finishParentHire after losing kill backed off: %v", err)
	}
	final, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent final: %v", err)
	}
	if final.State != registry.StateIdle || final.WinnerEngagementID == nil || *final.WinnerEngagementID != winnerID {
		t.Fatalf("finisher's write did not land: state=%q winner=%v", final.State, final.WinnerEngagementID)
	}
}

type erroringJudge struct{}

func (erroringJudge) Judge(ctx context.Context, candidates []gate.Candidate) (int, string, error) {
	return 0, "", fmt.Errorf("erroringJudge: deliberate failure")
}

func TestKillParentHire_AttemptsFinishFirstOnAllTerminalUndecided(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)

	parentID := mintTestParent(t, opts, "bead-1", 2)
	winnerID := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	loserID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{winnerID, loserID})
	writeTestEnvelope(t, opts.EnvelopeRoot, winnerID, 1, envelope.StatusSuccess, "winning text")
	writeTestEnvelope(t, opts.EnvelopeRoot, loserID, 1, envelope.StatusError, "")

	result, err := KillParentHire(context.Background(), opts, events, parentID, false)
	if err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if result.Outcome != "idle" || result.NoOp {
		t.Fatalf("expected outcome=idle (D-sample0021 attempt-finish-first), got %+v", result)
	}

	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateIdle {
		t.Fatalf("expected parent state idle, got %q", parent.State)
	}
	if parent.WinnerEngagementID == nil || *parent.WinnerEngagementID != winnerID {
		t.Fatalf("expected winner %s, got %+v", winnerID, parent.WinnerEngagementID)
	}

	parentTypes := eventTypesForTest(t, opts.LogDir, parentID)
	finishedCount := 0
	for _, ty := range parentTypes {
		if ty == string(pevent.EngagementParentFinished) {
			finishedCount++
		}
	}
	if finishedCount != 1 {
		t.Fatalf("expected exactly 1 engagement_parent_finished event, got %d (%v)", finishedCount, parentTypes)
	}
	data := lastEventDataForTest(t, opts.LogDir, parentID, string(pevent.EngagementParentFinished))
	if data["outcome"] != "idle" {
		t.Fatalf("expected outcome=idle on the parent's terminal event, got %+v", data)
	}
}

func TestKillParentHire_FailedFinishLeavesBeadOpen(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts.Judge = erroringJudge{}
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events := newTestEvents(t, opts)

	parentID := mintTestParent(t, opts, "bead-1", 2)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	v2 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1, v2})
	writeTestEnvelope(t, opts.EnvelopeRoot, v1, 1, envelope.StatusSuccess, "text one")
	writeTestEnvelope(t, opts.EnvelopeRoot, v2, 1, envelope.StatusSuccess, "text two")

	result, err := KillParentHire(context.Background(), opts, events, parentID, false)
	if err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if result.Outcome != "error" {
		t.Fatalf("expected outcome=error (finish attempt failed, fell through to force-error), got %+v", result)
	}
	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateError {
		t.Fatalf("expected parent state error, got %q", parent.State)
	}
	if len(runner.released) != 0 {
		t.Fatalf("kill must not let a failed election release the bead, got %v", runner.released)
	}
}

func lastEventDataForTest(t *testing.T, logDir, engagementID, wantType string) map[string]interface{} {
	t.Helper()
	path := filepath.Join(logDir, pevent.StreamFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read event stream %s: %v", path, err)
	}
	var last map[string]interface{}
	for _, line := range splitLines(data) {
		if len(line) == 0 {
			continue
		}
		var ev pevent.Event
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatalf("decode event line %q: %v", line, err)
		}
		if ev.EngagementID == engagementID && ev.EventType == wantType {
			last = ev.Data
		}
	}
	if last == nil {
		t.Fatalf("no %s event found for %s", wantType, engagementID)
	}
	return last
}

func eventTypesForTest(t *testing.T, logDir, engagementID string) []string {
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
	lines := splitLines(data)
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		var ev pevent.Event
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatalf("decode event line %q: %v", line, err)
		}
		if ev.EngagementID == engagementID {
			types = append(types, ev.EventType)
		}
	}
	return types
}

func containsType(types []string, want string) bool {
	for _, ty := range types {
		if ty == want {
			return true
		}
	}
	return false
}

func TestHarvestBase_ARefThatIsAFlagIsRefused(t *testing.T) {
	if got := harvestBase(context.Background(), HireOptions{RepoRoot: gitTestRepo(t), BaseRef: "--all"}, &registry.Row{}); got.Err == nil || got.OID != nil {
		t.Fatalf("a flag was taken for a commit: %+v", got)
	}
}

func TestArchiveTimeCompatibility(t *testing.T) {
	const id = "eng_archive"
	repo := gitTestRepo(t)
	opts := HireOptions{RepoRoot: repo, ArchiveRoot: t.TempDir()}
	branch := worktree.BranchName("codex", id)
	path, err := worktree.Create(t.Context(), repo, t.TempDir(), id, branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := worktree.DoIn(t.Context(), repo, path, branch, opts.ArchiveRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	want, err := archiveTimestamp(archive)
	if err != nil || want == "" {
		t.Fatalf("new timestamp: %q, %v", want, err)
	}
	if got, found, err := existingKillArchive(t.Context(), opts, id); err != nil || !found || got != want {
		t.Fatalf("recovery: %q %v %v, want %q", got, found, err, want)
	}
	legacy := worktree.Archive{TarPath: id + "-20261201T020304Z.tar.gz"}
	if got, err := archiveTimestamp(legacy); err != nil || got != "2026-12-01T02:03:04Z" {
		t.Fatalf("legacy timestamp: %q %v", got, err)
	}
}
