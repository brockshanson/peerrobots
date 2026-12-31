package engage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestPrepareHireVoiceRejectsSymbolicBaseRefBeforeWorktree(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatal(err)
	}
	events := newTestEvents(t, opts)
	_, _, err = prepareHireVoice(context.Background(), opts, &fakeLauncher{seat: "codex"}, events, "bead-1", "")
	if err == nil || !strings.Contains(err.Error(), "full immutable commit OID") {
		t.Fatalf("prepareHireVoice error = %v, want symbolic base refusal", err)
	}
	if _, statErr := os.Stat(opts.WorktreeRoot); !os.IsNotExist(statErr) {
		t.Fatalf("symbolic base created a worktree root: %v", statErr)
	}
}

func TestMintHire_ResumeHire_SurvivesAcrossCalls(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	mintLauncher := &fakeLauncher{seat: "codex"}

	mint, err := MintHire(context.Background(), opts, mintLauncher)
	if err != nil {
		t.Fatalf("MintHire: %v", err)
	}
	if mint.Refused {
		t.Fatalf("MintHire unexpectedly refused: %+v", mint.RefusedVoice)
	}
	if mint.EngagementID == "" {
		t.Fatal("MintHire returned an empty engagement id")
	}
	if mint.BeadID == "" {
		t.Fatal("MintHire returned an empty bead id")
	}

	if mintLauncher.capturedBrief != "" {
		t.Fatalf("MintHire invoked the provider (captured brief %q); it must only mint, never invoke", mintLauncher.capturedBrief)
	}
	row, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load after MintHire: %v", err)
	}
	if row.State != registry.StateMinting {
		t.Fatalf("row.State = %q, want minting", row.State)
	}
	if row.Verb != "hire" {
		t.Fatalf("row.Verb = %q, want hire", row.Verb)
	}

	resumeLauncher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	result, err := ResumeHire(context.Background(), mint.EngagementID, opts, resumeLauncher)
	if err != nil {
		t.Fatalf("ResumeHire: %v", err)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("expected 1 voice, got %d", len(result.Voices))
	}
	v := result.Voices[0]
	if v.Failed || v.Refused {
		t.Fatalf("expected success, got failed=%v refused=%v", v.Failed, v.Refused)
	}
	if v.EngagementID != mint.EngagementID {
		t.Fatalf("ResumeHire produced a different engagement id: %q, want %q", v.EngagementID, mint.EngagementID)
	}
	if resumeLauncher.capturedBrief == "" {
		t.Fatal("ResumeHire never invoked the provider")
	}

	finalRow, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load after ResumeHire: %v", err)
	}
	if finalRow.State == registry.StateMinting {
		t.Fatalf("row still state=minting after ResumeHire; the lane never advanced")
	}
}

func TestResumeHire_RefusesNonMintingRow(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	mintLauncher := &fakeLauncher{seat: "codex"}

	mint, err := MintHire(context.Background(), opts, mintLauncher)
	if err != nil {
		t.Fatalf("MintHire: %v", err)
	}

	firstLauncher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	if _, err := ResumeHire(context.Background(), mint.EngagementID, opts, firstLauncher); err != nil {
		t.Fatalf("first ResumeHire: %v", err)
	}

	secondLauncher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	if _, err := ResumeHire(context.Background(), mint.EngagementID, opts, secondLauncher); err == nil {
		t.Fatal("second ResumeHire on an already-resumed engagement succeeded; want a refusal")
	}
	if secondLauncher.capturedBrief != "" {
		t.Fatalf("second ResumeHire invoked the provider (captured brief %q); the guard did not hold", secondLauncher.capturedBrief)
	}
}

func TestResumeHire_RejectsSymbolicRecordedBaseCommit(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	mint, err := MintHire(context.Background(), opts, &fakeLauncher{seat: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Update(opts.RegistryRoot, mint.EngagementID, func(row *registry.Row) error {
		row.BaseCommit = "HEAD"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	if _, err := ResumeHire(context.Background(), mint.EngagementID, opts, launcher); err == nil || !strings.Contains(err.Error(), "invalid base_commit") {
		t.Fatalf("ResumeHire error = %v, want recorded symbolic-base refusal", err)
	}
	if launcher.capturedBrief != "" {
		t.Fatalf("ResumeHire invoked provider after invalid custody: %q", launcher.capturedBrief)
	}
	row, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil || row.State != registry.StateMinting {
		t.Fatalf("invalid custody changed row to %+v, err=%v", row, err)
	}
}

func TestResumeHire_LegacyRowWithoutBaseCommitStillResumes(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	mint, err := MintHire(context.Background(), opts, &fakeLauncher{seat: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Update(opts.RegistryRoot, mint.EngagementID, func(row *registry.Row) error {
		row.BaseCommit = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, opts.RepoRoot, "advanced-after-legacy-mint.txt")
	launcher := &deliverableWritingLauncher{
		fakeLauncher:       fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		deliverableName:    "legacy-resume.txt",
		deliverableContent: "captured from a legacy resume\n",
	}
	if _, err := ResumeHire(context.Background(), mint.EngagementID, opts, launcher); err != nil {
		t.Fatalf("ResumeHire legacy row: %v", err)
	}
	if launcher.capturedBrief == "" {
		t.Fatal("legacy row never reached provider")
	}
	event := lastEventDataForTest(t, opts.LogDir, mint.EngagementID, string(pevent.EngagementCaptured))
	effect, ok := event["effect_observation"].(map[string]interface{})
	if !ok || effect["basis"] != "base" || effect["added"] != float64(1) || effect["deleted"] != float64(0) {
		t.Fatalf("legacy resume capture effect = %+v, want +1/-0 against its resolved lane base", effect)
	}
}

func TestInvokeHireVoice_RejectsSymbolicBaseRefBeforeProvider(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	mint, err := MintHire(context.Background(), opts, &fakeLauncher{seat: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	brief, err := os.ReadFile(row.Brief.Path)
	if err != nil {
		t.Fatal(err)
	}
	events := newTestEvents(t, opts)
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	invokeOpts := opts
	invokeOpts.BaseRef = "HEAD"
	invokeOpts.Stderr = os.Stderr
	_, err = invokeHireVoice(context.Background(), invokeOpts, launcher, events, &hirePrep{
		row:            row,
		workdir:        mint.Workdir,
		branchName:     mint.BranchName,
		effectiveBrief: string(brief),
		granted:        row.Fence,
	})
	if err == nil || !strings.Contains(err.Error(), "full immutable base commit OID") {
		t.Fatalf("invokeHireVoice error = %v, want symbolic-base refusal", err)
	}
	if launcher.capturedBrief != "" {
		t.Fatalf("invokeHireVoice reached provider with symbolic base: %q", launcher.capturedBrief)
	}
	after, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil || after.State != registry.StateMinting {
		t.Fatalf("symbolic-base invoke changed row to %+v, err=%v", after, err)
	}
}

func TestInvokeHireVoice_GuardsAgainstDoubleInvoke(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	mintLauncher := &fakeLauncher{seat: "codex"}

	mint, err := MintHire(context.Background(), opts, mintLauncher)
	if err != nil {
		t.Fatalf("MintHire: %v", err)
	}
	row, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	briefBytes, err := os.ReadFile(row.Brief.Path)
	if err != nil {
		t.Fatalf("read brief: %v", err)
	}
	newPrep := func() *hirePrep {
		r := *row
		return &hirePrep{
			row:            &r,
			workdir:        mint.Workdir,
			branchName:     mint.BranchName,
			effectiveBrief: string(briefBytes),
			granted:        row.Fence,
		}
	}
	invokeOpts := opts
	invokeOpts.Seat = row.Seat
	invokeOpts.ModelRequested = row.ModelRequested
	invokeOpts.BaseRef = row.BaseCommit
	invokeOpts.Stderr = os.Stderr

	firstLauncher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	events1, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("event writer: %v", err)
	}
	if _, err := invokeHireVoice(context.Background(), invokeOpts, firstLauncher, events1, newPrep()); err != nil {
		t.Fatalf("first invokeHireVoice: %v", err)
	}

	secondLauncher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	events2, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("event writer: %v", err)
	}
	if _, err := invokeHireVoice(context.Background(), invokeOpts, secondLauncher, events2, newPrep()); err == nil {
		t.Fatal("second invokeHireVoice on an already-invoking row succeeded; want the minting-state guard to refuse it")
	}
	if secondLauncher.capturedBrief != "" {
		t.Fatalf("second invokeHireVoice invoked the provider (captured brief %q); the guard did not hold", secondLauncher.capturedBrief)
	}
}

func TestMintHire_LiftsMultiVoiceRefusal(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 3
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	mint, err := MintHire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("MintHire with Voices=3: %v", err)
	}
	if mint.Refused {
		t.Fatalf("expected an admitted parent mint, got refused: %+v", mint.RefusedVoice)
	}
	if len(mint.Voices) != 3 {
		t.Fatalf("expected 3 voice ids, got %d: %+v", len(mint.Voices), mint.Voices)
	}
	parent, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatalf("load parent row: %v", err)
	}
	if parent.State != registry.StateInvoking {
		t.Fatalf("expected parent state invoking (D11), got %q", parent.State)
	}
	if len(parent.VoiceEngagementIDs) != 3 {
		t.Fatalf("expected 3 voice_engagement_ids on parent, got %d", len(parent.VoiceEngagementIDs))
	}
}

func TestMintHire_SingleVoice_NoParentRow(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 1
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	mint, err := MintHire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("MintHire with Voices=1: %v", err)
	}
	if len(mint.Voices) != 0 {
		t.Fatalf("expected no parent Voices slice for N=1, got %+v", mint.Voices)
	}
	entries, err := filepath.Glob(filepath.Join(opts.RegistryRoot, "*.json"))
	if err != nil {
		t.Fatalf("read registry root: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly 1 registry row (the sole voice, no parent) for N=1, found %d", len(entries))
	}
}

func TestAChangedBriefIsNeverSent(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	mint, err := MintHire(context.Background(), opts, &fakeLauncher{seat: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	change := func(id string) {
		t.Helper()
		row, err := registry.Load(opts.RegistryRoot, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(row.Brief.Path, []byte("another file"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	change(mint.EngagementID)
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	if _, err := ResumeHire(context.Background(), mint.EngagementID, opts, launcher); err == nil || !strings.Contains(err.Error(), "not the request that was saved") || launcher.capturedBrief != "" {
		t.Errorf("the worker: %v, sent %q", err, launcher.capturedBrief)
	}

	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	if opts, err = normalizeHireOptions(opts, false); err != nil {
		t.Fatal(err)
	}
	events := newTestEvents(t, opts)
	parent := mintTestParent(t, opts, "bead-1", 1)
	voice := mintTerminalVoice(t, opts, parent, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parent, []string{voice})
	if _, err := KillParentHire(context.Background(), opts, events, parent, false); err != nil {
		t.Fatal(err)
	}
	change(parent)
	if _, err := RedispatchParentHire(context.Background(), opts, launcher, events, parent); err == nil || !strings.Contains(err.Error(), "not the request that was saved") || len(runner.claims) != 0 {
		t.Errorf("redispatch: %v, claimed %v", err, runner.claims)
	}
	old, err := registry.Load(opts.RegistryRoot, parent)
	if err != nil {
		t.Fatal(err)
	}
	candidates := []gate.Candidate{{Status: string(envelope.StatusSuccess)}}
	attachChanges(context.Background(), opts, old, []*registry.Row{old}, candidates)
	if candidates[0].Brief != "" {
		t.Errorf("the judge gets %q", candidates[0].Brief)
	}
}
