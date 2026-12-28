package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func mintOne(t *testing.T, opts MintOptions, sessionID, subagentType, prompt string) *MintResult {
	t.Helper()
	opts.Payload = PreToolUsePayload{SessionID: sessionID, ToolName: "Agent", ToolUseID: "tu-" + subagentType}
	opts.Payload.ToolInput.SubagentType = subagentType
	opts.Payload.ToolInput.Prompt = prompt
	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnPreToolUse: %v", err)
	}
	if !result.Allowed {
		t.Fatalf("mint refused: %s", result.DenyReason)
	}
	return result
}

func TestHarvest_ReadsOutputPathNotLastAssistantMessage(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
	minted := mintOne(t, opts, "sess-h1", "lean-worker", "find the widget")

	mustWriteFile(t, minted.HarvestPath, []byte("the widget is in aisle 5"))

	hopts := HarvestOptions{
		RegistryRoot: opts.RegistryRoot,
		PendingRoot:  opts.PendingRoot,
		EnvelopeRoot: opts.EnvelopeRoot,
		BlobRoot:     opts.BlobRoot,
		LogDir:       opts.LogDir,
		HarvestRoot:  opts.HarvestRoot,
		AgentsDir:    opts.AgentsDir,
	}
	hopts.Payload = SubagentStopPayload{
		SessionID:            "sess-h1",
		AgentType:            "lean-worker",
		AgentID:              "agent-abc",
		AgentTranscriptPath:  "/some/path/subagents/agent-abc.jsonl",
		LastAssistantMessage: "I could not find it",
		HookEventName:        "SubagentStop",
	}

	result, err := HarvestOnSubagentStop(hopts)
	if err != nil {
		t.Fatalf("HarvestOnSubagentStop: %v", err)
	}
	if !result.Matched {
		t.Fatal("expected a matched harvest")
	}
	if !result.Captured {
		t.Fatalf("expected Captured=true, envelope=%+v", result.Envelope)
	}
	if result.Envelope.Status != envelope.StatusSuccess {
		t.Fatalf("envelope.Status = %s, want success", result.Envelope.Status)
	}

	data := mustReadBlob(t, result.Envelope.Response.BlobPath)
	if string(data) != "the widget is in aisle 5" {
		t.Fatalf("harvested content = %q, want the harvest-file content, not last_assistant_message", data)
	}

	row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.State != registry.StateIdle {
		t.Fatalf("row.State = %s, want idle", row.State)
	}
}

func TestHarvest_MissingOutputPathIsLoudNotLastAssistantMessage(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
	minted := mintOne(t, opts, "sess-h2", "lean-worker", "find the widget")

	hopts := HarvestOptions{
		RegistryRoot: opts.RegistryRoot,
		PendingRoot:  opts.PendingRoot,
		EnvelopeRoot: opts.EnvelopeRoot,
		BlobRoot:     opts.BlobRoot,
		LogDir:       opts.LogDir,
		HarvestRoot:  opts.HarvestRoot,
		AgentsDir:    opts.AgentsDir,
	}
	hopts.Payload = SubagentStopPayload{
		SessionID:            "sess-h2",
		AgentType:            "lean-worker",
		AgentTranscriptPath:  "/some/path/subagents/agent-xyz.jsonl",
		LastAssistantMessage: "here is a great answer nobody asked to persist",
	}

	result, err := HarvestOnSubagentStop(hopts)
	if err != nil {
		t.Fatalf("HarvestOnSubagentStop: %v", err)
	}
	if !result.Matched {
		t.Fatal("expected a matched harvest (the mint DID happen)")
	}
	if result.Captured {
		t.Fatal("expected Captured=false — a message-only result must not count as captured")
	}
	if result.Envelope.Status != envelope.StatusError {
		t.Fatalf("envelope.Status = %s, want error", result.Envelope.Status)
	}
	if result.Envelope.Error == nil || result.Envelope.Error.Code != "harvest_output_missing" {
		t.Fatalf("envelope.Error = %+v, want code harvest_output_missing", result.Envelope.Error)
	}

	row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.State != registry.StateError {
		t.Fatalf("row.State = %s, want error (never idle — dispatch notes: idle fires before AND after a real result, so it cannot be evidence)", row.State)
	}
}

func TestHarvest_UnmatchedIsLoudNotSilent(t *testing.T) {
	opts := testRoots(t)
	hopts := HarvestOptions{
		RegistryRoot: opts.RegistryRoot,
		PendingRoot:  opts.PendingRoot,
		EnvelopeRoot: opts.EnvelopeRoot,
		BlobRoot:     opts.BlobRoot,
		LogDir:       opts.LogDir,
		HarvestRoot:  opts.HarvestRoot,
		AgentsDir:    opts.AgentsDir,
	}
	hopts.Payload = SubagentStopPayload{SessionID: "sess-never-minted", AgentType: "lean-worker"}

	result, err := HarvestOnSubagentStop(hopts)
	if err != nil {
		t.Fatalf("HarvestOnSubagentStop: %v", err)
	}
	if result.Matched {
		t.Fatal("expected Matched=false for a session with no pending mint")
	}
}

func TestLaunchPathFromTranscript_SoftDiscriminator(t *testing.T) {
	cases := []struct {
		path string
		want LaunchPath
	}{
		{"/home/u/.claude/subagents/agent-abc123.jsonl", LaunchAgentTool},
		{"/home/u/.claude/subagents/workflows/wf_9f8e/agent-abc123.jsonl", LaunchWorkflowInternal},
	}
	for _, c := range cases {
		if got := LaunchPathFromTranscript(c.path); got != c.want {
			t.Errorf("LaunchPathFromTranscript(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

func TestClaimHarvest_IsExclusive(t *testing.T) {
	root := filepath.Join(t.TempDir(), "harvested")

	first, err := claimHarvest(root, "sess-1", "eng_1")
	if err != nil {
		t.Fatalf("claimHarvest (first): %v", err)
	}
	if !first {
		t.Fatalf("claimHarvest (first) = false, want true")
	}

	second, err := claimHarvest(root, "sess-1", "eng_1")
	if err != nil {
		t.Fatalf("claimHarvest (second): %v", err)
	}
	if second {
		t.Fatalf("claimHarvest (second) = true, want false (already claimed)")
	}

	other, err := claimHarvest(root, "sess-1", "eng_2")
	if err != nil {
		t.Fatalf("claimHarvest (other id): %v", err)
	}
	if !other {
		t.Fatalf("claimHarvest (other id) = false, want true")
	}
}

func TestHarvest_DuplicateHarvestAttemptIsRefusedLoudly(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
	minted := mintOne(t, opts, "sess-dup-harvest", "lean-worker", "find the widget")
	mustWriteFile(t, minted.HarvestPath, []byte("the widget is in aisle 5"))

	harvestClaimRoot := filepath.Join(t.TempDir(), "harvested")
	claimed, err := claimHarvest(harvestClaimRoot, "sess-dup-harvest", minted.EngagementID)
	if err != nil {
		t.Fatalf("claimHarvest (pre-seed): %v", err)
	}
	if !claimed {
		t.Fatalf("claimHarvest (pre-seed) = false, want true on a fresh marker root")
	}

	hopts := HarvestOptions{
		RegistryRoot:     opts.RegistryRoot,
		PendingRoot:      opts.PendingRoot,
		EnvelopeRoot:     opts.EnvelopeRoot,
		BlobRoot:         opts.BlobRoot,
		LogDir:           opts.LogDir,
		HarvestRoot:      opts.HarvestRoot,
		AgentsDir:        opts.AgentsDir,
		HarvestClaimRoot: harvestClaimRoot,
	}
	hopts.Payload = SubagentStopPayload{
		SessionID:           "sess-dup-harvest",
		AgentType:           "lean-worker",
		AgentID:             "agent-abc",
		AgentTranscriptPath: "/some/path/subagents/agent-abc.jsonl",
		HookEventName:       "SubagentStop",
	}

	result, err := HarvestOnSubagentStop(hopts)
	if err == nil {
		t.Fatalf("HarvestOnSubagentStop = (%+v, nil), want a loud error for an already-harvested engagement_id", result)
	}
	if !strings.Contains(err.Error(), "duplicate harvest") {
		t.Fatalf("HarvestOnSubagentStop error = %q, want it to name a duplicate harvest attempt", err.Error())
	}
	if result != nil {
		t.Fatalf("HarvestOnSubagentStop result = %+v, want nil alongside the error", result)
	}

	row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.State != registry.StateInvoking {
		t.Fatalf("row.State = %s, want StateInvoking (the guard must fire before any registry.Save)", row.State)
	}
}

func mustReadBlob(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read blob %s: %v", path, err)
	}
	return data
}
