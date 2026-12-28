package reaper_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/harness"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func gitTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "config", "user.email", "test@example.com")
	gitRun(t, dir, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "README.md")
	gitRun(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func testRow(t *testing.T) (repoRoot, path, branch string, row *registry.Row) {
	t.Helper()
	repoRoot = gitTestRepo(t)
	id := "eng_reaper_test"
	branch = worktree.BranchName("codex", id)
	var err error
	path, err = worktree.Create(context.Background(), repoRoot, filepath.Join(t.TempDir(), "worktrees"), id, branch, "HEAD")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	row = &registry.Row{EngagementID: id, Seat: "codex", State: registry.StateIdle, Workdir: &path}
	return repoRoot, path, branch, row
}

func TestArchiveLoser_RefusesMissingWorkdirWithoutWriting_R1(t *testing.T) {
	registryRoot := t.TempDir()
	row := &registry.Row{EngagementID: "eng_no_workdir", Seat: "codex", State: registry.StateIdle}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	if _, err := reaper.ArchiveLoserIn(context.Background(), t.TempDir(), registryRoot, t.TempDir(), row, "winner eng_winner"); err == nil {
		t.Fatal("expected row with no workdir to be refused")
	}
	reloaded, err := registry.Load(registryRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != registry.StateIdle || reloaded.RetiredAt != nil || reloaded.RetireReason != nil {
		t.Fatalf("row must remain unchanged, got %+v", reloaded)
	}
}

func TestArchiveLoser_ArchivesAndRetiresWithoutDestroying_R2(t *testing.T) {
	repoRoot, path, branch, row := testRow(t)
	registryRoot := t.TempDir()
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	result, err := reaper.ArchiveLoserIn(context.Background(), repoRoot, registryRoot, filepath.Join(t.TempDir(), "archive"), row, "winner eng_winner")
	if err != nil {
		t.Fatalf("ArchiveLoserIn: %v", err)
	}
	if result.Bundle.BundlePath == "" && result.Bundle.ContainedIn == "" {
		t.Fatalf("archive holds neither a bundle nor a containing branch: %+v", result.Bundle)
	}
	for _, artifact := range []string{result.Bundle.TarPath, result.Bundle.ManifestPath} {
		if _, err := os.Stat(artifact); err != nil {
			t.Fatalf("archive artifact %s: %v", artifact, err)
		}
	}
	reloaded, err := registry.Load(registryRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.State != registry.StateRetired || reloaded.RetireReason == nil || !strings.Contains(*reloaded.RetireReason, "eng_winner") {
		t.Fatalf("row not retired with winner reason: %+v", reloaded)
	}
	if reloaded.RetiredAt == nil {
		t.Fatal("retired row has no retired_at")
	}
	if _, err := time.Parse(time.RFC3339, *reloaded.RetiredAt); err != nil {
		t.Fatalf("retired_at is not RFC3339: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("archive must not destroy worktree: %v", err)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "branch", "--list", branch)); got == "" {
		t.Fatalf("archive must not delete branch %s", branch)
	}
}

func TestArchiveLoser_SourceNeverCallsDestroy_R3(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate test source")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(thisFile), "reaper.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "worktree.Destroy") {
		t.Fatal("reaper.go must never call worktree.Destroy")
	}
}

func TestArchiveLoser_SaveFailureNamesAlreadyWrittenArtifacts_R4(t *testing.T) {
	repoRoot, path, _, row := testRow(t)
	if err := os.WriteFile(filepath.Join(path, "unique.txt"), []byte("lane-only commit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, path, "add", "unique.txt")
	gitRun(t, path, "commit", "-qm", "lane-only commit")
	registryRoot := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(registryRoot, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	_, err := reaper.ArchiveLoserIn(context.Background(), repoRoot, registryRoot, archiveRoot, row, "winner eng_winner")
	if err == nil {
		t.Fatal("expected registry save failure")
	}
	entries, readErr := os.ReadDir(archiveRoot)
	if readErr != nil || len(entries) != 3 {
		t.Fatalf("archive should be written before save failure, entries=%v err=%v", entries, readErr)
	}
	var bundlePath, tarPath string
	for _, entry := range entries {
		path := filepath.Join(archiveRoot, entry.Name())
		if strings.HasSuffix(entry.Name(), ".bundle") {
			bundlePath = path
		} else if strings.HasSuffix(entry.Name(), ".tar.gz") {
			tarPath = path
		}
	}
	if bundlePath == "" || tarPath == "" || !strings.Contains(err.Error(), bundlePath) || !strings.Contains(err.Error(), tarPath) {
		t.Fatalf("save failure must name both recoverable artifact paths; bundle=%s tar=%s err=%v", bundlePath, tarPath, err)
	}
}

func TestArchiveLoser_BranchNameAgreesWithHire_W5(t *testing.T) {
	repoRoot := gitTestRepo(t)
	root := t.TempDir()
	responsePath := filepath.Join(root, "response.txt")
	if err := os.WriteFile(responsePath, []byte("response"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := engage.Hire(context.Background(), engage.HireOptions{
		Brief:          "test branch agreement",
		Seat:           "codex",
		ModelRequested: "test-model",
		RepoRoot:       repoRoot,
		WorktreeRoot:   filepath.Join(root, "worktrees"),
		ArchiveRoot:    filepath.Join(root, "archive"),
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		LogDir:         filepath.Join(root, "events"),
		BeadRunner:     bead.NoopRunner{},
	}, hireLauncher{responsePath: responsePath})
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	voice := result.Voices[0]
	if want := worktree.BranchName(voice.Row.Seat, voice.EngagementID); voice.BranchName != want {
		t.Fatalf("hire branch %q, reaper convention %q", voice.BranchName, want)
	}
	if _, err := reaper.ArchiveLoserIn(context.Background(), repoRoot, filepath.Join(root, "registry"), filepath.Join(root, "archive"), voice.Row, "winner eng_winner"); err != nil {
		t.Fatalf("ArchiveLoserIn must archive the real hire branch %s: %v", voice.BranchName, err)
	}
}

type hireLauncher struct{ responsePath string }

func (hireLauncher) Seat() driver.SeatID { return "codex" }
func (hireLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (hireLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, fmt.Errorf("Capture should not be called")
}
func (hireLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		granted[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Honor}
	}
	granted[fence.SlatFS] = fence.SlatProfile{Mode: req[fence.SlatFS], Enforcement: fence.Enforced}
	return granted, nil
}
func (l hireLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	one := int64(1)
	return &envelope.Envelope{
		EngagementID: e.EngagementID,
		Turn:         e.Turn,
		Seat:         "codex",
		DriverTier:   string(driver.TierProcess),
		Status:       envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(),
		Usage:        envelope.Usage{Availability: envelope.UsageReported, Input: &one, Output: &one},
		Response:     &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: l.responsePath, Bytes: 8},
	}, nil
}
func (hireLauncher) Resume(context.Context, *driver.Engagement, string) (*envelope.Envelope, error) {
	return nil, fmt.Errorf("Resume should not be called")
}

type workflowReaperTestRoots struct {
	registry  string
	blobs     string
	envelopes string
	events    string
	pending   string
	sessions  string
}

func newWorkflowReaperTestRoots(t *testing.T) workflowReaperTestRoots {
	t.Helper()
	root := t.TempDir()
	return workflowReaperTestRoots{
		registry:  filepath.Join(root, "registry"),
		blobs:     filepath.Join(root, "blobs"),
		envelopes: filepath.Join(root, "envelopes"),
		events:    filepath.Join(root, "events"),
		pending:   filepath.Join(root, "workflow-pending"),
		sessions:  filepath.Join(root, "sessions"),
	}
}

func mintReaperWorkflowBoundary(t *testing.T, roots workflowReaperTestRoots, sessionID, taskID, runID string, transcriptMTime time.Time) (string, string) {
	t.Helper()
	sessionDir := filepath.Join(roots.sessions, sessionID)
	transcriptPath := filepath.Join(sessionDir, sessionID+".jsonl")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcriptPath, []byte("parent transcript is intentionally never parsed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(transcriptPath, transcriptMTime, transcriptMTime); err != nil {
		t.Fatal(err)
	}
	pre := harness.WorkflowPreToolUsePayload{SessionID: sessionID, TranscriptPath: transcriptPath, ToolName: "Workflow", ToolUseID: "toolu_" + sessionID}
	pre.ToolInput.Script = "phase('reaper test')"
	pre.ToolInput.Description = "reaper test"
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
		t.Fatalf("mint workflow boundary = %+v, %v", minted, err)
	}
	post := harness.WorkflowPostToolUsePayload{SessionID: sessionID, TranscriptPath: transcriptPath, ToolName: "Workflow", ToolUseID: pre.ToolUseID}
	post.ToolResponse.Status = "async_launched"
	post.ToolResponse.TaskID = taskID
	post.ToolResponse.RunID = runID
	post.ToolResponse.TranscriptDir = filepath.Join(sessionDir, "subagents", "workflows", runID)
	post.ToolResponse.WorkflowName = "reaper-test"
	if _, err := harness.EnrichWorkflowPostToolUse(harness.WorkflowEnrichmentOptions{
		Payload:             post,
		RegistryRoot:        roots.registry,
		LogDir:              roots.events,
		WorkflowPendingRoot: roots.pending,
		Stderr:              io.Discard,
	}); err != nil {
		t.Fatalf("enrich workflow boundary: %v", err)
	}
	return minted.EngagementID, filepath.Join(sessionDir, "tasks", taskID+".output")
}

func TestSweepWorkflowBoundaries_EvidenceLadder_B5(t *testing.T) {
	roots := newWorkflowReaperTestRoots(t)
	now := time.Now().UTC().Truncate(time.Second)
	completedID, completedOutput := mintReaperWorkflowBoundary(t, roots, "complete", "task-complete", "wf_complete", now)
	fastID, fastOutput := mintReaperWorkflowBoundary(t, roots, "fast", "task-fast", "wf_fast", now)
	liveID, _ := mintReaperWorkflowBoundary(t, roots, "live", "task-live", "wf_live", now)
	deadID, _ := mintReaperWorkflowBoundary(t, roots, "dead", "task-dead", "wf_dead", now.Add(-61*time.Minute))
	if err := os.MkdirAll(filepath.Dir(completedOutput), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(completedOutput, []byte(`{"result":"ok","workflowProgress":{"agents":[{"tokens":13},{"tokens":29}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(fastOutput), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fastOutput, nil, 0o644); err != nil {
		t.Fatal(err)
	}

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
		t.Fatalf("SweepWorkflowBoundaries = %v", err)
	}
	if result.Captured != 1 || result.FailedFast != 1 || result.FailedOrphaned != 1 || result.LeftOpen != 1 {
		t.Fatalf("sweep result = %+v, want one of each evidence-ladder verdict", result)
	}
	for id, want := range map[string]registry.State{
		completedID: registry.StateIdle,
		fastID:      registry.StateError,
		liveID:      registry.StateInvoking,
		deadID:      registry.StateError,
	} {
		row, err := registry.Load(roots.registry, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.State != want {
			t.Fatalf("row %s state = %s, want %s", id, row.State, want)
		}
	}
	completeEnvelope, err := os.ReadFile(filepath.Join(roots.envelopes, completedID, "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var env envelope.Envelope
	if err := json.Unmarshal(completeEnvelope, &env); err != nil {
		t.Fatal(err)
	}
	if env.Usage.Output == nil || *env.Usage.Output != 42 {
		t.Fatalf("reaped output token spend = %+v, want 42 from workflowProgress", env.Usage)
	}
	for id, wantEvidence := range map[string]string{
		completedID: "parseable_task_output",
		fastID:      "zero_byte_task_output",
		deadID:      "absent_task_output_dead_parent_transcript",
	} {
		data := workflowTerminusEventData(t, roots.events, id)
		if got := data["mechanism"]; got != "reaped" {
			t.Fatalf("boundary %s mechanism = %#v, want reaped", id, got)
		}
		if got := data["reap_evidence"]; got != wantEvidence {
			t.Fatalf("boundary %s reap evidence = %#v, want %q", id, got, wantEvidence)
		}
	}
}

func TestSweepWorkflowBoundaries_UnenrichedNeedsDeadSessionAndAgeFloor(t *testing.T) {
	roots := newWorkflowReaperTestRoots(t)
	created := time.Now().UTC().Truncate(time.Second)
	sessionID := "unenriched"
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
	pre := harness.WorkflowPreToolUsePayload{SessionID: sessionID, TranscriptPath: transcriptPath, ToolName: "Workflow", ToolUseID: "toolu-unenriched"}
	pre.ToolInput.Script = "phase('unenriched')"
	pre.ToolInput.Description = "unenriched"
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
		t.Fatalf("mint unenriched boundary = %+v, %v", minted, err)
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
		t.Fatal(err)
	}
	if result.FailedOrphaned != 1 {
		t.Fatalf("unenriched sweep result = %+v, want orphaned failure after age floor", result)
	}
	data := workflowTerminusEventData(t, roots.events, minted.EngagementID)
	if got := data["reap_evidence"]; got != "unenriched_boundary_dead_session_after_age_floor" {
		t.Fatalf("unenriched reaper evidence = %#v, want explicit age-floor marker", got)
	}
}

func workflowTerminusEventData(t *testing.T, eventsDir, engagementID string) map[string]interface{} {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(eventsDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var event struct {
			EngagementID string                 `json:"engagement_id"`
			EventType    string                 `json:"event_type"`
			Data         map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.EngagementID == engagementID && event.EventType == "workflow_terminated" {
			return event.Data
		}
	}
	t.Fatalf("no workflow_terminated event for %s", engagementID)
	return nil
}
