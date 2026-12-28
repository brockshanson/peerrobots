package harness

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestDumpArtifactsForConformance(t *testing.T) {
	if os.Getenv("PEER_CONFORMANCE_DUMP") != "1" {
		return
	}

	happyRoot := requireEnv(t, "PEER_HARNESS_CONFORMANCE_HAPPY_DIR")
	runHappyPathDump(t, happyRoot)

	refusalRoot := requireEnv(t, "PEER_HARNESS_CONFORMANCE_REFUSAL_DIR")
	runPolicyRefusalDump(t, refusalRoot)

	missingRoot := requireEnv(t, "PEER_HARNESS_CONFORMANCE_MISSING_DIR")
	runMissingHarvestDump(t, missingRoot)
}

func requireEnv(t *testing.T, key string) string {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		t.Fatalf("%s must be set when PEER_CONFORMANCE_DUMP=1", key)
	}
	return v
}

func rootOptions(root string) MintOptions {
	return MintOptions{
		RegistryRoot: filepath.Join(root, "registry"),
		BlobRoot:     filepath.Join(root, "blobs"),
		EnvelopeRoot: filepath.Join(root, "envelopes"),
		LogDir:       filepath.Join(root, "events"),
		PendingRoot:  filepath.Join(root, "pending"),
		HarvestRoot:  filepath.Join(root, "harvest"),
		AgentsDir:    filepath.Join(root, "agents"),
	}
}

func runHappyPathDump(t *testing.T, root string) {
	t.Helper()
	opts := rootOptions(root)
	writeAgentDef(t, opts.AgentsDir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
	opts.Payload = PreToolUsePayload{SessionID: "conformance-session", ToolName: "Agent", ToolUseID: "tu-happy"}
	opts.Payload.ToolInput.SubagentType = "lean-worker"
	opts.Payload.ToolInput.Prompt = "conformance dump: happy path"

	mintResult, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("happy-path dump: MintOnPreToolUse: %v", err)
	}
	if !mintResult.Allowed {
		t.Fatalf("happy-path dump: expected allowed, got refused: %s", mintResult.DenyReason)
	}

	if err := os.MkdirAll(filepath.Dir(mintResult.HarvestPath), 0o755); err != nil {
		t.Fatalf("happy-path dump: mkdir harvest dir: %v", err)
	}
	if err := os.WriteFile(mintResult.HarvestPath, []byte("conformance harvest result"), 0o644); err != nil {
		t.Fatalf("happy-path dump: write harvest file: %v", err)
	}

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
		SessionID:            "conformance-session",
		AgentType:            "lean-worker",
		AgentID:              "agent-happy",
		AgentTranscriptPath:  "/tmp/subagents/agent-happy.jsonl",
		LastAssistantMessage: "done",
	}
	if _, err := HarvestOnSubagentStop(hopts); err != nil {
		t.Fatalf("happy-path dump: HarvestOnSubagentStop: %v", err)
	}
}

func runPolicyRefusalDump(t *testing.T, root string) {
	t.Helper()
	opts := rootOptions(root)
	writeAgentDef(t, opts.AgentsDir, "handoff-worker", "name: handoff-worker\ntools: Read, Write, Edit, Bash")

	policy := fence.Request{
		fence.SlatFS:       "live",
		fence.SlatLedger:   "write",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "inherit",
	}
	opts.Policy = &policy
	opts.Payload = PreToolUsePayload{SessionID: "conformance-session", ToolName: "Agent", ToolUseID: "tu-refusal"}
	opts.Payload.ToolInput.SubagentType = "handoff-worker"
	opts.Payload.ToolInput.Prompt = "conformance dump: policy refusal"

	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("refusal dump: MintOnPreToolUse: %v", err)
	}
	if result.Allowed {
		t.Fatal("refusal dump: expected the policy to refuse a Bash-capable agent")
	}
}

func runMissingHarvestDump(t *testing.T, root string) {
	t.Helper()
	opts := rootOptions(root)
	writeAgentDef(t, opts.AgentsDir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
	opts.Payload = PreToolUsePayload{SessionID: "conformance-session", ToolName: "Agent", ToolUseID: "tu-missing"}
	opts.Payload.ToolInput.SubagentType = "lean-worker"
	opts.Payload.ToolInput.Prompt = "conformance dump: missing harvest"

	mintResult, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("missing-harvest dump: MintOnPreToolUse: %v", err)
	}
	if !mintResult.Allowed {
		t.Fatalf("missing-harvest dump: expected allowed, got refused: %s", mintResult.DenyReason)
	}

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
		SessionID:            "conformance-session",
		AgentType:            "lean-worker",
		AgentID:              "agent-missing",
		AgentTranscriptPath:  "/tmp/subagents/agent-missing.jsonl",
		LastAssistantMessage: "here is a chat answer, never written to a file",
	}
	if _, err := HarvestOnSubagentStop(hopts); err != nil {
		t.Fatalf("missing-harvest dump: HarvestOnSubagentStop: %v", err)
	}
}
