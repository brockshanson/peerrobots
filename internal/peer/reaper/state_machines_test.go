package reaper_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/harness"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestReapEngagementWorktrees_AbandonedRowIsTerminalizedWhenReaped(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, engagementID, _, _ := reapTestFixture(t, registry.StateInvoking, "bounded")
	writeReapTestLease(t, registryRoot, engagementID, "test-host", 999999, time.Now().Add(-time.Hour))
	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  filepath.Join(t.TempDir(), "archive"),
		Probe:        func(int) bool { return false },
		Host:         "test-host",
	})
	if err != nil || result.Removed != 1 {
		t.Fatalf("reap = %+v, %v; want one removal", result, err)
	}
	row, err := registry.Load(registryRoot, engagementID)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.State != registry.StateError {
		t.Fatalf("reaped abandoned row state = %s, want error", row.State)
	}
}

func TestSweepWorkflowBoundaries_OneUnreadableRowDoesNotAbortThePass(t *testing.T) {
	roots := newWorkflowReaperTestRoots(t)
	created := time.Now().UTC().Truncate(time.Second)
	var ids []string
	for _, sessionID := range []string{"first", "second"} {
		sessionDir := filepath.Join(roots.sessions, sessionID)
		transcriptPath := filepath.Join(sessionDir, sessionID+".jsonl")
		if err := os.MkdirAll(sessionDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(transcriptPath, []byte("dead parent"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(transcriptPath, created.Add(-61*time.Minute), created.Add(-61*time.Minute)); err != nil {
			t.Fatal(err)
		}
		pre := harness.WorkflowPreToolUsePayload{SessionID: sessionID, TranscriptPath: transcriptPath, ToolName: "Workflow", ToolUseID: "toolu-" + sessionID}
		pre.ToolInput.Script = "phase('" + sessionID + "')"
		pre.ToolInput.Description = sessionID
		minted, err := harness.MintOnWorkflowPreToolUse(harness.MintWorkflowOptions{
			Payload:             pre,
			RegistryRoot:        roots.registry,
			BlobRoot:            roots.blobs,
			EnvelopeRoot:        roots.envelopes,
			LogDir:              roots.events,
			WorkflowPendingRoot: roots.pending,
			HomeAgentsDir:       harness.DisableHomeAgentsDir,
			Stderr:              io.Discard,
		})
		if err != nil || !minted.Allowed {
			t.Fatalf("mint %s = %+v, %v", sessionID, minted, err)
		}
		ids = append(ids, minted.EngagementID)
	}
	if err := os.WriteFile(filepath.Join(roots.registry, ids[0]+".json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := created.Add(3 * time.Hour)
	result, err := reaper.SweepWorkflowBoundaries(reaper.WorkflowSweepOptions{
		RegistryRoot:        roots.registry,
		BlobRoot:            roots.blobs,
		EnvelopeRoot:        roots.envelopes,
		LogDir:              roots.events,
		WorkflowPendingRoot: roots.pending,
		DeadAfter:           60 * time.Minute,
		UnenrichedAgeFloor:  2 * time.Hour,
		Now:                 func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("one unreadable boundary aborted the sweep: %v", err)
	}
	if result.FailedOrphaned != 1 {
		t.Fatalf("healthy dead boundary not swept: %+v", result)
	}
	if len(result.Errors) != 1 || result.Errors[0].EngagementID != ids[0] {
		t.Fatalf("unreadable boundary not reported: %+v", result.Errors)
	}
}

func TestSweepAskPlans_FiltersSidecarsAndReportsCorruptRows(t *testing.T) {
	plan, root := mintStrandedAskPlan(t)
	const corruptID = "000-corrupt"
	if err := os.WriteFile(filepath.Join(root, corruptID+".json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, plan.ParentID+".lease.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr, err := os.CreateTemp(t.TempDir(), "ask-plan-sweep-stderr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stderr.Close() })

	result, err := reaper.SweepAskPlans(reaper.AskPlanSweepOptions{
		RegistryRoot: root,
		Probe:        func(int) bool { return true },
		Now:          time.Now,
		Stderr:       stderr,
	})
	if err != nil {
		t.Fatalf("SweepAskPlans: %v", err)
	}
	if result.Visited != 1 {
		t.Fatalf("healthy ask parent was not swept: %+v", result)
	}
	if len(result.Errors) != 1 || result.Errors[0].EngagementID != corruptID {
		t.Fatalf("load errors = %+v, want only %s", result.Errors, corruptID)
	}
	stderrBytes, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stderrBytes), corruptID) {
		t.Fatalf("stderr did not report corrupt row: %q", stderrBytes)
	}
}

func mintStrandedAskPlan(t *testing.T) (*engage.AskPlan, string) {
	t.Helper()
	root := t.TempDir()
	base := engage.AskOptions{
		Request:        "plan child",
		Seat:           "codex",
		ModelRequested: "gpt-5.6-terra",
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		ScratchRoot:    filepath.Join(root, "scratch"),
		LogDir:         filepath.Join(root, "events"),
		SessionID:      "test-session",
		RunID:          "test-run",
	}
	second := base
	second.Request = "second child"
	responsePath := filepath.Join(root, "response")
	launchers := []driver.Launcher{hireLauncher{responsePath: responsePath}, hireLauncher{responsePath: responsePath}}
	plan, err := engage.MintAskPlan(context.Background(), []engage.AskOptions{base, second}, launchers)
	if err != nil {
		t.Fatalf("MintAskPlan: %v", err)
	}
	for _, c := range plan.Children {
		row, err := registry.Load(base.RegistryRoot, c.EngagementID)
		if err != nil || row.State != registry.StateMinting {
			t.Fatalf("child %s not minting: %+v %v", c.EngagementID, row, err)
		}
	}
	return plan, base.RegistryRoot
}

func askPlanSweep(t *testing.T, registryRoot string, now time.Time, alive bool) *reaper.AskPlanSweepResult {
	t.Helper()
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { devnull.Close() })
	result, err := reaper.SweepAskPlans(reaper.AskPlanSweepOptions{
		RegistryRoot: registryRoot,
		Probe:        func(int) bool { return alive },
		Host:         host,
		Now:          func() time.Time { return now },
		Stderr:       devnull,
	})
	if err != nil {
		t.Fatalf("SweepAskPlans: %v", err)
	}
	return result
}

func mustState(t *testing.T, root, id string, want registry.State) {
	t.Helper()
	row, err := registry.Load(root, id)
	if err != nil {
		t.Fatalf("load %s: %v", id, err)
	}
	if row.State != want {
		t.Fatalf("%s state = %s, want %s", id, row.State, want)
	}
}

func TestSweepAskPlans_SettlesAParentStrandedBeforeItsChildrenStarted(t *testing.T) {
	plan, root := mintStrandedAskPlan(t)
	later := time.Now().Add(3 * time.Hour)

	askPlanSweep(t, root, later, true)
	mustState(t, root, plan.ParentID, registry.StateInvoking)
	for _, c := range plan.Children {
		mustState(t, root, c.EngagementID, registry.StateMinting)
	}

	askPlanSweep(t, root, later, false)
	for _, c := range plan.Children {
		mustState(t, root, c.EngagementID, registry.StateError)
	}
	mustState(t, root, plan.ParentID, registry.StateError)
}

func TestSweepAskPlans_SettlesAParentWhoseLastChildWasAbandoned(t *testing.T) {
	plan, root := mintStrandedAskPlan(t)
	first, second := plan.Children[0].EngagementID, plan.Children[1].EngagementID
	for id, state := range map[string]registry.State{first: registry.StateIdle, second: registry.StateInvoking} {
		s := state
		if _, err := registry.Update(root, id, func(r *registry.Row) error { r.State = s; return nil }); err != nil {
			t.Fatalf("advance %s: %v", id, err)
		}
	}
	host, _ := os.Hostname()
	writeReapTestLease(t, root, second, host, 999999, time.Now().Add(-time.Hour))

	result := askPlanSweep(t, root, time.Now(), false)
	mustState(t, root, second, registry.StateError)
	mustState(t, root, first, registry.StateIdle)
	mustState(t, root, plan.ParentID, registry.StateIdle)
	if len(result.Entries) != 1 || result.Entries[0].Settled != string(registry.StateIdle) || !strings.Contains(strings.Join(result.Entries[0].TerminalizedChildren, ","), second) {
		t.Fatalf("sweep did not report its settlement: %+v", result.Entries)
	}
}
