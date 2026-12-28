package engage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestTerminalizeVoiceForWorkerFailure_DoesNotDependOnAuthorityRecovery(t *testing.T) {
	opts, mint, _ := h3Mint(t, 1)
	row, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	broken := opts
	broken.MCPConfig = &hireauth.Config{}
	if _, err := PrepareRecoveredHireOptions(context.Background(), row, broken); err == nil {
		t.Fatal("broken authority fixture unexpectedly recovered; the regression needs terminalization to bypass recovery")
	}
	writeTestLease(t, opts.RegistryRoot, mint.EngagementID, 999999)
	if err := TerminalizeVoiceForWorkerFailure(broken, newTestEvents(t, opts), mint.EngagementID, errors.New("authority unavailable")); err != nil {
		t.Fatalf("TerminalizeVoiceForWorkerFailure() = %v, want it to preserve a terminal record when recovery failed", err)
	}
	row, err = registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil || row.State != registry.StateError {
		t.Fatalf("row after terminalization = %+v, %v; want state=error", row, err)
	}
	if _, err := envelope.ReadTurn(opts.EnvelopeRoot, mint.EngagementID, 0); err != nil {
		t.Fatalf("terminalization left no error envelope: %v", err)
	}
	if _, err := os.Stat(filepath.Join(opts.RegistryRoot, mint.EngagementID+".lease.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("terminalization left the lease sidecar: %v", err)
	}
	types := eventTypesForTest(t, opts.LogDir, mint.EngagementID)
	if !containsType(types, "engagement_failed") {
		t.Fatalf("terminalization events = %v, want engagement_failed", types)
	}
}

func TestKillParentHire_AllRefusedParentStaysErrorAndIsANoOp(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 2
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  fence.Violation{Slat: fence.SlatNet, Requested: "allow", CeilingMode: "deny"},
		fenceCeil: fence.Profile{},
	}
	mint, err := MintHire(context.Background(), opts, launcher)
	if err != nil || !mint.Refused {
		t.Fatalf("MintHire: refused=%v err=%v", mint != nil && mint.Refused, err)
	}
	opts, err = normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	releasesBefore := len(runner.released)

	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), mint.EngagementID, false)
	if err != nil {
		t.Fatalf("KillParentHire on an already-error parent: %v", err)
	}
	if !result.NoOp || result.Outcome != string(registry.StateError) {
		t.Fatalf("kill of an already-terminal parent = %+v, want NoOp outcome=error", result)
	}
	parent, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateError || parent.WinnerEngagementID != nil {
		t.Fatalf("parent after kill: state=%s winner=%v, want error with no winner", parent.State, parent.WinnerEngagementID)
	}
	if len(runner.released) != releasesBefore {
		t.Fatalf("kill released the bead again: %v", runner.released)
	}
}

func TestReaperZeroSuccessErrorBlocksLateElectionAndFinish(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	parentID := mintTestParent(t, opts, "bead-1", 2)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateError)
	v2 := mintTerminalVoice(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1, v2})

	// The last voice's worker has written its own terminal row but has not
	// yet reached claimElection when `peer hire reap` runs.
	sweep, err := reaper.SweepParentedHires(reaper.ParentSweepOptions{RegistryRoot: opts.RegistryRoot, Host: "test-host", Now: time.Now})
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(sweep.Entries) != 1 || sweep.Entries[0].Outcome != reaper.ParentSweepAllAbandonedErrored {
		t.Fatalf("sweep entries = %+v, want all_abandoned_errored", sweep.Entries)
	}

	if _, err := claimElection(opts.RegistryRoot, parentID, v2); err == nil {
		t.Fatal("claimElection claimed a parent the reaper already terminalized")
	}
	if _, err := FinishParent(context.Background(), opts, newTestEvents(t, opts), parentID); err == nil {
		t.Fatal("FinishParent ran on a parent the reaper already terminalized")
	}
	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateError || parent.WinnerEngagementID != nil || parent.GateClaimedBy != nil {
		t.Fatalf("parent = state %s winner %v claim %v, want error, no winner, no claim", parent.State, parent.WinnerEngagementID, parent.GateClaimedBy)
	}
}
