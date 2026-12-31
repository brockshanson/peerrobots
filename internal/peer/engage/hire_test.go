package engage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func gitTestRepo(t *testing.T) string {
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
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hire test repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-q", "-m", "initial")
	return dir
}

func testHireOpts(t *testing.T, repoRoot string) HireOptions {
	t.Helper()
	root := t.TempDir()
	return HireOptions{
		Brief:          "do the thing",
		Seat:           "codex",
		ModelRequested: "gpt-5.6-terra",
		RepoRoot:       repoRoot,
		WorktreeRoot:   filepath.Join(root, "worktrees"),
		ArchiveRoot:    filepath.Join(root, "archive"),
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		LogDir:         filepath.Join(root, "events"),
		SessionID:      "test-session",
		RunID:          "test-run",
		BeadRunner:     bead.NoopRunner{},
	}
}

func successEnvelope(t *testing.T) *envelope.Envelope {
	t.Helper()
	one := int64(1)
	ref, err := blob.Write(t.TempDir(), []byte("response text"))
	if err != nil {
		t.Fatalf("write response blob: %v", err)
	}
	return &envelope.Envelope{
		Status:       envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(),
		Usage:        envelope.Usage{Availability: envelope.UsageReported, Input: &one, Output: &one},
		Response:     &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
	}
}

func TestHire_SingleVoice_Success(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("expected 1 voice, got %d", len(result.Voices))
	}
	v := result.Voices[0]
	if v.Failed || v.Refused {
		t.Fatalf("expected success, got failed=%v refused=%v", v.Failed, v.Refused)
	}
	if _, err := os.Stat(v.Workdir); err != nil {
		t.Fatalf("worktree %s does not exist: %v", v.Workdir, err)
	}
	if v.Row.Workdir == nil || *v.Row.Workdir != v.Workdir {
		t.Fatalf("row.Workdir not persisted: %+v", v.Row.Workdir)
	}
	if v.Row.BeadID == nil || *v.Row.BeadID != result.BeadID {
		t.Fatalf("row.BeadID not persisted: %+v", v.Row.BeadID)
	}
	if v.Row.Tenure != "bounded" {
		t.Fatalf("expected tenure bounded at hire time, got %q", v.Row.Tenure)
	}
	if v.Row.Verb != "hire" {
		t.Fatalf("expected verb hire, got %q", v.Row.Verb)
	}
	if result.GateDecision != nil {
		t.Fatalf("single voice should not produce a gate decision, got %+v", result.GateDecision)
	}
}

func TestHire_PreservesDriverFenceDowngradeInStoredResult(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Seat = "gemini"
	hireRequest := fence.Request{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "write",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}
	env := successEnvelope(t)
	env.Fence = postRunHashDowngrade(hireRequest)
	env.FenceBasis = fence.BasisApplied
	env.FenceDowngrade = postRunHashDowngradeRecord(hireRequest)
	launcher := &fakeLauncher{seat: "gemini", invokeEnv: env}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	voice := result.Voices[0]
	if !fence.IsComplete(launcher.capturedFence) || launcher.capturedFence[fence.SlatFS].Enforcement != fence.Enforced {
		t.Fatalf("Invoke Fence = %+v, want complete enforced preflight grant", launcher.capturedFence)
	}
	if !voice.Failed || voice.Capture.Captured || voice.CaptureError == nil {
		t.Fatalf("post-run fence downgrade must withhold capture, got failed=%v capture=%+v captureErr=%v", voice.Failed, voice.Capture, voice.CaptureError)
	}
	if voice.Envelope.Response == nil {
		t.Fatal("capture refusal discarded the provider response")
	}
	response, err := os.ReadFile(voice.Envelope.Response.BlobPath)
	if err != nil || string(response) != "response text" {
		t.Fatalf("hire response = %q, %v; want retained provider message", response, err)
	}
	for _, slat := range fence.AllSlats {
		if got := voice.Envelope.Fence[slat]; got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnmeasured {
			t.Errorf("Hire envelope fence[%s] = %+v, want honor/unmeasured", slat, got)
		}
	}
	stored, err := readStoredEnvelope(opts.EnvelopeRoot, voice.EngagementID, 1)
	if err != nil {
		t.Fatalf("read stored envelope: %v", err)
	}
	if stored.Status != envelope.StatusError || stored.Response == nil || stored.Fence[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("stored result did not retain response with honor downgrade: %+v", stored)
	}
	row, err := registry.Load(opts.RegistryRoot, voice.EngagementID)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.Fence[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("row fs fence = %q, want downgraded honor", row.Fence[fence.SlatFS].Enforcement)
	}
	if row.PostRunFenceDowngrade == nil || row.PostRunFenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged {
		t.Fatalf("row did not retain binary-identity taint: %+v", row.PostRunFenceDowngrade)
	}
	var failed map[string]interface{}
	for _, event := range readEvents(t, opts.LogDir) {
		if event["event_type"] == "engagement_failed" {
			failed, _ = event["data"].(map[string]interface{})
		}
	}
	downgrade, _ := failed["fence_downgrade"].(map[string]interface{})
	if downgrade == nil || downgrade["reason"] != "binary_identity_changed" {
		t.Fatalf("failure event did not record the typed fence downgrade: %v", failed)
	}
	slats, _ := downgrade["slats"].([]interface{})
	if len(slats) != len(fence.AllSlats) {
		t.Fatalf("failure event recorded %d downgraded slats, want %d: %v", len(slats), len(fence.AllSlats), failed)
	}
}

func TestHire_SignInPreflightRefusesBeforeProvider(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	launcher := &fakeLauncher{seat: "codex", preflightErr: errors.New("fixture signed out")}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.Voices) != 1 || !result.Voices[0].Refused || result.Voices[0].Envelope == nil {
		t.Fatalf("Hire result = %+v, want one refused voice with a turn-zero envelope", result)
	}
	if launcher.preflightCalls != 1 || launcher.capturedBrief != "" {
		t.Fatalf("preflight/provider calls = %d/%q, want 1/no provider invocation", launcher.preflightCalls, launcher.capturedBrief)
	}
	if got := result.Voices[0].Envelope.Error; got == nil || got.Code != "sign_in_required" {
		t.Fatalf("refusal envelope error = %+v, want sign_in_required", got)
	}
	persisted, err := registry.Load(opts.RegistryRoot, result.Voices[0].EngagementID)
	if err != nil {
		t.Fatalf("load refused hire row: %v", err)
	}
	if persisted.State != registry.StateError || persisted.Turns != 0 {
		t.Fatalf("refused hire row state/turns = %s/%d, want error/0", persisted.State, persisted.Turns)
	}
}

func TestHire_ForegroundBeadTitle_HonestPluralization(t *testing.T) {
	repoRoot := gitTestRepo(t)

	runner1 := &titleRecordingBeadRunner{}
	opts1 := testHireOpts(t, repoRoot)
	opts1.BeadRunner = runner1
	launcher1 := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	if _, err := Hire(context.Background(), opts1, launcher1); err != nil {
		t.Fatalf("Hire (N=1): %v", err)
	}
	if len(runner1.titles) != 1 {
		t.Fatalf("N=1: expected exactly 1 Create call, got %d: %v", len(runner1.titles), runner1.titles)
	}
	if want := "hire: do the thing (1 voice dispatched)"; runner1.titles[0] != want {
		t.Fatalf("N=1 foreground bead title = %q, want %q", runner1.titles[0], want)
	}

	runner3 := &titleRecordingBeadRunner{}
	opts3 := testHireOpts(t, repoRoot)
	opts3.BeadRunner = runner3
	opts3.Voices = 3
	calls := 0
	launcher3 := &sequencedLauncher{
		envelopes: []*envelope.Envelope{successEnvelope(t), successEnvelope(t), successEnvelope(t)},
		calls:     &calls,
	}
	if _, err := hireAttempts(opts3, launcher3); err != nil {
		t.Fatalf("Hire (N=3): %v", err)
	}
	if len(runner3.titles) != 1 {
		t.Fatalf("N=3: expected exactly 1 Create call, got %d: %v", len(runner3.titles), runner3.titles)
	}
	if want := "hire: do the thing (3 voices dispatched)"; runner3.titles[0] != want {
		t.Fatalf("N=3 foreground bead title = %q, want %q", runner3.titles[0], want)
	}
}

type fenceAdvisorLauncher struct {
	fakeLauncher
	advisory string
}

func (f *fenceAdvisorLauncher) FenceAdvisory(req fence.Request) string { return f.advisory }

const testFenceAdvisory = "FENCE ADVISORY: do not write to .agents/ or .git/ or .codex/\n\n"

func TestHire_FenceAdvisor_AdvisoryPrependedToBrief(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.BeadRunner = &recordingBeadRunner{}
	launcher := &fenceAdvisorLauncher{
		fakeLauncher: fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		advisory:     testFenceAdvisory,
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	engagementID := result.Voices[0].EngagementID
	wantArtifactPreamble := assignedArtifactPreamble(artifactPath(result.Voices[0].Workdir, engagementID))
	if !strings.HasPrefix(launcher.capturedBrief, wantArtifactPreamble) {
		t.Fatalf("expected brief to start with the sample0129 assigned-artifact preamble, got prefix %q", launcher.capturedBrief[:min(len(launcher.capturedBrief), 200)])
	}
	rest := strings.TrimPrefix(launcher.capturedBrief, wantArtifactPreamble)
	if !strings.HasPrefix(rest, testFenceAdvisory) {
		t.Fatalf("expected the FenceAdvisor's advisory to follow the sample0129 preamble, got %q", rest[:min(len(rest), 80)])
	}
	if !strings.Contains(launcher.capturedBrief, ledgerBrokerBrief) {
		t.Fatalf("expected advisory to be prepended AHEAD of ledgerBrokerBrief, not replace it")
	}
	if !strings.HasSuffix(launcher.capturedBrief, opts.Brief) {
		t.Fatalf("expected the caller's own brief to remain at the end, got %q", launcher.capturedBrief)
	}
}

func TestHire_NonFenceAdvisorDriver_BriefUnchanged(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.BeadRunner = &recordingBeadRunner{}
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	engagementID := result.Voices[0].EngagementID
	want := assignedArtifactPreamble(artifactPath(result.Voices[0].Workdir, engagementID)) + ledgerBrokerBrief + opts.Brief
	if launcher.capturedBrief != want {
		t.Fatalf("expected brief unchanged from the pre-D4 composition for a non-FenceAdvisor driver:\ngot:  %q\nwant: %q", launcher.capturedBrief, want)
	}
}

func TestHire_Unfenced_RequiresDoubleConfirm(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Unfenced = true
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	_, err := Hire(context.Background(), opts, launcher)
	if err == nil {
		t.Fatal("expected Hire to refuse --unfenced without --confirm-unfenced")
	}

	entries, _ := os.ReadDir(opts.WorktreeRoot)
	if len(entries) != 0 {
		t.Fatalf("expected no worktrees created on precheck refusal, found %d", len(entries))
	}
}

func TestHire_FailingEventWriter_NoRegistryRow(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	opts.LogDir = filepath.Join(blocker, "events")

	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	if _, err := Hire(context.Background(), opts, launcher); err == nil {
		t.Fatal("expected Hire to return an error when the event writer cannot be opened")
	}

	entries, _ := os.ReadDir(opts.RegistryRoot)
	if len(entries) != 0 {
		t.Fatalf("expected no registry row when the event writer fails before any voice starts, found %d", len(entries))
	}
	wtEntries, _ := os.ReadDir(opts.WorktreeRoot)
	if len(wtEntries) != 0 {
		t.Fatalf("expected no worktree created, found %d", len(wtEntries))
	}
}

func TestHire_FenceFailure_RowCreatedAlreadyValid(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  fence.Violation{Slat: fence.SlatNet, Requested: "allow", CeilingMode: "deny"},
		fenceCeil: fence.Profile{},
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("expected 1 voice, got %d", len(result.Voices))
	}
	v := result.Voices[0]
	if !v.Refused {
		t.Fatal("expected a fence refusal")
	}

	row, err := registry.Load(opts.RegistryRoot, v.EngagementID)
	if err != nil {
		t.Fatalf("load registry row: %v", err)
	}
	if row.Fence == nil {
		t.Fatal("expected row.Fence to be populated at Create time, never left nil")
	}
	if row.FenceBasis != fence.BasisRefusedCeiling {
		t.Fatalf("expected row.FenceBasis %q, got %q", fence.BasisRefusedCeiling, row.FenceBasis)
	}
}

type stubJudge struct{ winner int }

func (s stubJudge) Judge(ctx context.Context, candidates []gate.Candidate) (int, string, error) {
	return s.winner, "stub judge picked the configured winner", nil
}

func TestHire_CompetingVoices_GatePicksWinner_LoserArchived(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 2

	calls := 0
	launcher := &sequencedLauncher{
		envelopes: []*envelope.Envelope{successEnvelope(t), {
			Status:       envelope.StatusError,
			Continuation: envelope.NoneContinuation(),
			Error:        &envelope.Error{Code: "provider_invocation_failed", Message: "boom"},
			Usage:        envelope.CaptureFailedUsage(),
		}},
		calls: &calls,
	}

	result, err := hireAttempts(opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.Voices) != 2 {
		t.Fatalf("expected 2 voices, got %d", len(result.Voices))
	}
	if result.GateDecision == nil {
		t.Fatal("expected a gate decision for a competing hire")
	}
	winner := result.Voices[result.GateDecision.WinnerIndex]
	if winner.Failed || winner.Refused {
		t.Fatalf("gate picked a non-successful voice: %+v", winner)
	}

	if result.Voices[0].Workdir == result.Voices[1].Workdir {
		t.Fatal("expected independent worktrees per voice")
	}
	if result.Voices[0].EngagementID == result.Voices[1].EngagementID {
		t.Fatal("expected independent engagement ids per voice")
	}

	var loser *HireVoice
	for _, v := range result.Voices {
		if v != winner {
			loser = v
		}
	}
	archived, ok := result.ArchivedLosers[loser.EngagementID]
	if !ok {
		t.Fatalf("expected loser %s to be archived", loser.EngagementID)
	}
	if _, err := gitCommitOID(context.Background(), repoRoot, worktree.BranchName("codex", loser.EngagementID)); archived.Bundle.BundlePath == "" && err != nil {
		t.Fatalf("loser has neither a bundle nor its branch: %+v: %v", archived.Bundle, err)
	}
	if _, err := os.Stat(archived.Bundle.BundlePath); archived.Bundle.BundlePath != "" && err != nil {
		t.Fatalf("archive bundle missing: %v", err)
	}
	if _, err := os.Stat(archived.Bundle.TarPath); err != nil {
		t.Fatalf("archive tarball missing: %v", err)
	}
	if _, err := os.Stat(loser.Workdir); err != nil {
		t.Fatalf("loser worktree was destroyed, not just archived (O3 violation): %v", err)
	}

	reloaded, err := registry.Load(opts.RegistryRoot, loser.EngagementID)
	if err != nil {
		t.Fatalf("reload loser row: %v", err)
	}
	if reloaded.State != registry.StateRetired {
		t.Fatalf("expected loser row state retired, got %q", reloaded.State)
	}
	if reloaded.RetireReason == nil {
		t.Fatal("expected a retire reason naming the winner")
	}
}

func TestHire_CompetingVoices_ShareOneDelegationID(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 2
	calls := 0
	launcher := &sequencedLauncher{
		envelopes: []*envelope.Envelope{successEnvelope(t), successEnvelope(t)},
		calls:     &calls,
	}
	result, err := hireAttempts(opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.Voices) != 2 {
		t.Fatalf("expected 2 voices, got %d", len(result.Voices))
	}
	first := result.Voices[0].Row.DelegationID
	if first == "" {
		t.Fatal("expected a non-empty delegation id")
	}
	for i, v := range result.Voices {
		if v.Row.DelegationID != first {
			t.Fatalf("voice %d delegation id %q != voice 0's %q — every voice of one hire must share one dlg_", i, v.Row.DelegationID, first)
		}
	}
	events := readEvents(t, opts.LogDir)
	if len(events) == 0 {
		t.Fatal("vacuity guard: no events written")
	}
	for i, ev := range events {
		if ev["delegation_id"] != first {
			t.Fatalf("event %d (%v) delegation_id = %v, want %q", i, ev["event_type"], ev["delegation_id"], first)
		}
	}
}

func TestHire_EveryEventOfOneAttemptCarriesItsDelegationID(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	calls := 0
	result, err := Hire(context.Background(), opts, &sequencedLauncher{envelopes: []*envelope.Envelope{successEnvelope(t)}, calls: &calls})
	if err != nil {
		t.Fatal(err)
	}
	events := readEvents(t, opts.LogDir)
	if len(events) == 0 || result.DelegationID == "" {
		t.Fatalf("%d events, delegation id %q", len(events), result.DelegationID)
	}
	for _, ev := range events {
		if ev["delegation_id"] != result.DelegationID {
			t.Fatalf("event %v carries %v, want %q", ev["event_type"], ev["delegation_id"], result.DelegationID)
		}
	}
}

type sequencedLauncher struct {
	envelopes []*envelope.Envelope
	calls     *int
}

func (s *sequencedLauncher) Seat() driver.SeatID { return "codex" }
func (s *sequencedLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (s *sequencedLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}
func (s *sequencedLauncher) Fence(req fence.Request) (fence.Profile, error) {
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
func (s *sequencedLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	i := *s.calls
	*s.calls++
	if i >= len(s.envelopes) {
		return nil, fmt.Errorf("sequencedLauncher: no envelope configured for call %d", i)
	}
	env := *s.envelopes[i]
	env.EngagementID = e.EngagementID
	env.Turn = e.Turn
	if env.Status == envelope.StatusSuccess && env.Response == nil {
		ref, err := blob.Write(filepath.Join(os.TempDir(), "peerrobots-hire-test-blobs"), []byte("response text"))
		if err != nil {
			return nil, err
		}
		env.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
	}
	if env.Status == envelope.StatusSuccess && e.Workdir != nil && *e.Workdir != "" {
		path := filepath.Join(*e.Workdir, e.EngagementID+".result")
		if err := os.WriteFile(path, []byte("fake artifact"), 0o644); err != nil {
			return nil, fmt.Errorf("sequencedLauncher: write assigned artifact %s: %w", path, err)
		}
	}
	return &env, nil
}
func (s *sequencedLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	return nil, nil
}

func TestPromote_ConvertsBoundedToResumable(t *testing.T) {
	root := t.TempDir()
	regRoot := filepath.Join(root, "registry")
	id := "eng_test0000000000000000001"
	continuationID := "thread-abc"
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Name:                    "hire-codex-000001",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateIdle,
		Continuation:            &registry.ContinuationRef{Kind: "thread", ID: &continuationID, Scope: envelope.ScopeAnySession},
		CreatedAt:               "2026-08-06T00:00:00Z",
	}
	if err := registry.Create(regRoot, row); err != nil {
		t.Fatalf("seed registry row: %v", err)
	}

	promoted, err := Promote(id, PromoteOptions{RegistryRoot: regRoot, BeadID: "PeerRobots-test"})
	if err != nil {
		t.Fatalf("Promote: %v", err)
	}
	if promoted.Tenure != "resumable" {
		t.Fatalf("expected tenure resumable, got %q", promoted.Tenure)
	}
	if promoted.BeadID == nil || *promoted.BeadID != "PeerRobots-test" {
		t.Fatalf("expected bead attached, got %+v", promoted.BeadID)
	}

	reloaded, err := registry.Load(regRoot, id)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Tenure != "resumable" {
		t.Fatalf("promotion did not persist: tenure=%q", reloaded.Tenure)
	}
}

func TestPromote_RefusesNonBounded(t *testing.T) {
	root := t.TempDir()
	regRoot := filepath.Join(root, "registry")
	id := "eng_test0000000000000000002"
	continuationID := "thread-def"
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Tenure:                  "resumable",
		State:                   registry.StateIdle,
		Continuation:            &registry.ContinuationRef{Kind: "thread", ID: &continuationID, Scope: envelope.ScopeAnySession},
		CreatedAt:               "2026-08-06T00:00:00Z",
	}
	if err := registry.Create(regRoot, row); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := Promote(id, PromoteOptions{RegistryRoot: regRoot}); err != ErrNotBounded {
		t.Fatalf("expected ErrNotBounded, got %v", err)
	}
}

func TestPromote_RefusesNoContinuation(t *testing.T) {
	root := t.TempDir()
	regRoot := filepath.Join(root, "registry")
	id := "eng_test0000000000000000003"
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Tenure:                  "bounded",
		State:                   registry.StateIdle,
		CreatedAt:               "2026-08-06T00:00:00Z",
	}
	if err := registry.Create(regRoot, row); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := Promote(id, PromoteOptions{RegistryRoot: regRoot}); err != ErrNoContinuation {
		t.Fatalf("expected ErrNoContinuation, got %v", err)
	}
}

func TestPromote_RefusesEmptyScopeAsUnknown(t *testing.T) {
	root := t.TempDir()
	regRoot := filepath.Join(root, "registry")
	id := "eng_test000000000000000000_scope_unknown"
	continuationID := "legacy-thread"
	row := &registry.Row{
		EngagementSchemaVersion: "2.0.0",
		EngagementID:            id,
		Tenure:                  "bounded",
		State:                   registry.StateIdle,
		Continuation:            &registry.ContinuationRef{Kind: "thread", ID: &continuationID},
		CreatedAt:               "2026-08-06T00:00:00Z",
	}
	if err := registry.Create(regRoot, row); err != nil {
		t.Fatalf("seed: %v", err)
	}

	_, err := Promote(id, PromoteOptions{RegistryRoot: regRoot})
	if err != ErrScopeUnknown {
		t.Fatalf("expected ErrScopeUnknown, got %v", err)
	}
	if err == ErrScopeNotAnySession {
		t.Fatalf("empty continuation.scope must not report ErrScopeNotAnySession")
	}
}

func TestPromote_RefusesScopeNotAnySession(t *testing.T) {
	root := t.TempDir()
	regRoot := filepath.Join(root, "registry")
	id := "eng_test0000000000000000004"
	continuationID := "session-owning-only"
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Tenure:                  "bounded",
		State:                   registry.StateIdle,
		Continuation:            &registry.ContinuationRef{Kind: "session", ID: &continuationID, Scope: envelope.ScopeOwningSession},
		CreatedAt:               "2026-08-06T00:00:00Z",
	}
	if err := registry.Create(regRoot, row); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := Promote(id, PromoteOptions{RegistryRoot: regRoot}); err != ErrScopeNotAnySession {
		t.Fatalf("expected ErrScopeNotAnySession, got %v", err)
	}
}

func TestHire_ArchivedLoser_EmitsRetiredEventWithArtifactDigests(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 2

	calls := 0
	launcher := &sequencedLauncher{
		envelopes: []*envelope.Envelope{successEnvelope(t), {
			Status:       envelope.StatusError,
			Continuation: envelope.NoneContinuation(),
			Error:        &envelope.Error{Code: "provider_invocation_failed", Message: "boom"},
			Usage:        envelope.CaptureFailedUsage(),
		}},
		calls: &calls,
	}

	result, err := hireAttempts(opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.ArchivedLosers) != 1 {
		t.Fatalf("expected exactly 1 archived loser, got %d", len(result.ArchivedLosers))
	}

	raw, err := os.ReadFile(filepath.Join(opts.LogDir, pevent.StreamFile))
	if err != nil {
		t.Fatalf("read event stream: %v", err)
	}

	var retired []map[string]interface{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var ev map[string]interface{}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("decode event line %q: %v", line, err)
		}
		if ev["event_type"] == string(pevent.EngagementRetired) {
			retired = append(retired, ev)
		}
	}
	if len(retired) != 1 {
		t.Fatalf("expected exactly one engagement_retired event (one loser), got %d", len(retired))
	}

	var loserID string
	var archived *reaper.ArchiveLoserResult
	for id, a := range result.ArchivedLosers {
		loserID, archived = id, a
	}
	if retired[0]["engagement_id"] != loserID {
		t.Fatalf("engagement_retired carries %v, want the archived loser %s", retired[0]["engagement_id"], loserID)
	}

	data, _ := retired[0]["data"].(map[string]interface{})
	if data == nil {
		t.Fatal("engagement_retired carried no data payload")
	}
	if _, ok := data["usage_cumulative"]; !ok {
		t.Error("engagement_retired must carry usage_cumulative — it is required by the schema branch")
	}
	items, _ := data["artifacts"].([]interface{})
	wantPaths := map[string]string{"tar": archived.Bundle.TarPath}
	if archived.Bundle.BundlePath != "" {
		wantPaths["bundle"] = archived.Bundle.BundlePath
	}
	if len(items) != len(wantPaths) {
		t.Fatalf("expected %d artifacts (a bundle only for unmerged commits), got %d: %v", len(wantPaths), len(items), data["artifacts"])
	}

	byKind := map[string]map[string]interface{}{}
	for _, it := range items {
		a, _ := it.(map[string]interface{})
		kind, _ := a["kind"].(string)
		byKind[kind] = a
	}
	for kind, wantPath := range wantPaths {
		a, ok := byKind[kind]
		if !ok {
			t.Fatalf("no %s artifact on the retired event", kind)
		}
		if a["path"] != wantPath {
			t.Errorf("%s path %v, want %s", kind, a["path"], wantPath)
		}
		contents, err := os.ReadFile(wantPath)
		if err != nil {
			t.Fatalf("read %s artifact: %v", kind, err)
		}
		want := fmt.Sprintf("%x", sha256.Sum256(contents))
		if a["sha256"] != want {
			t.Errorf("%s sha256 %v, want %s (digest does not match the bytes on disk)", kind, a["sha256"], want)
		}
	}
}

func TestHire_HonorFence_OmitsArtifactPreambleAndTrustsMessage(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Seat = "gemini"
	const messageAnswer = "hire message channel answer"
	const strayArtifact = "a drifted hire voice wrote this despite receiving no instruction"
	messageRef, err := blob.Write(opts.BlobRoot, []byte(messageAnswer))
	if err != nil {
		t.Fatalf("write message response: %v", err)
	}
	opts.Unfenced, opts.UnfencedConfirmed = true, true
	launcher := &fakeLauncher{
		seat:            "gemini",
		fsHonorOnly:     true,
		artifactContent: []byte(strayArtifact),
		invokeEnv: &envelope.Envelope{
			Status:       envelope.StatusSuccess,
			Continuation: envelope.NoneContinuation(),
			Usage:        envelope.UnreportedUsage(),
			Response:     &envelope.Response{SHA256: messageRef.SHA256, Store: blob.StoreName, BlobPath: messageRef.Path, Bytes: messageRef.Bytes},
		},
	}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	v := result.Voices[0]
	if v.Failed || v.Refused {
		t.Fatalf("expected success, got failed=%v refused=%v env=%+v", v.Failed, v.Refused, v.Envelope)
	}
	if strings.Contains(launcher.capturedBrief, "ASSIGNED OUTPUT PATH") {
		t.Fatalf("fs=honor hire voice received an assigned-artifact instruction: %q", launcher.capturedBrief)
	}
	if !strings.HasSuffix(launcher.capturedBrief, opts.Brief) {
		t.Fatalf("expected the caller's own brief at the end with no preamble ahead of it, got %q", launcher.capturedBrief)
	}
	if v.Envelope == nil || v.Envelope.Response == nil {
		t.Fatalf("expected a message response, got %+v", v.Envelope)
	}
	got, err := os.ReadFile(v.Envelope.Response.BlobPath)
	if err != nil {
		t.Fatalf("read response blob: %v", err)
	}
	if string(got) != messageAnswer {
		t.Fatalf("response = %q, want the trusted message-channel answer %q", got, messageAnswer)
	}
	stray, err := os.ReadFile(artifactPath(v.Workdir, v.EngagementID))
	if err != nil {
		t.Fatalf("read stray artifact: %v", err)
	}
	if string(stray) != strayArtifact {
		t.Fatalf("stray artifact = %q, want %q (untouched, never trusted)", stray, strayArtifact)
	}
}

type brokenJudge struct{}

func (brokenJudge) Judge(context.Context, []gate.Candidate) (int, string, error) {
	return 0, "", errors.New("claude is not installed")
}

func TestHire_AFailedJudgeNamesTheFinishedHires(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.Voices = 3
	opts.Judge = brokenJudge{}
	calls := 0
	launcher := &sequencedLauncher{envelopes: []*envelope.Envelope{successEnvelope(t), {
		Status:       envelope.StatusError,
		Continuation: envelope.NoneContinuation(),
		Error:        &envelope.Error{Code: "provider_invocation_failed", Message: "boom"},
		Usage:        envelope.CaptureFailedUsage(),
	}, successEnvelope(t)}, calls: &calls}

	result, err := hireAttempts(opts, launcher)
	if err == nil || !strings.Contains(err.Error(), "claude is not installed") || !strings.Contains(err.Error(), "peer hire land <id> --preview") {
		t.Fatalf("the failure does not say why, or how to go on: %v", err)
	}
	for _, v := range result.Voices {
		if named := strings.Contains(err.Error(), v.EngagementID); named == v.Failed {
			t.Errorf("voice %s failed=%t, named=%t: %v", v.EngagementID, v.Failed, named, err)
		}
	}
}

func TestHire_EveryCopyFailedNamesNoWinner(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner, opts.Voices = runner, 2
	calls := 0
	failed := &envelope.Envelope{Status: envelope.StatusError, Continuation: envelope.NoneContinuation(),
		Error: &envelope.Error{Code: "provider_invocation_failed", Message: "boom"}, Usage: envelope.CaptureFailedUsage()}
	second := *failed
	result, err := hireAttempts(opts, &sequencedLauncher{envelopes: []*envelope.Envelope{failed, &second}, calls: &calls})
	if err != nil || len(result.Voices) != 2 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if result.GateDecision != nil || len(result.ArchivedLosers) != 0 || len(runner.released) != 1 {
		t.Fatalf("gate=%+v archived=%v released=%v", result.GateDecision, result.ArchivedLosers, runner.released)
	}
}
