package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func testRoots(t *testing.T) MintOptions {
	t.Helper()
	tmp := t.TempDir()
	return MintOptions{
		RegistryRoot:  filepath.Join(tmp, "registry"),
		BlobRoot:      filepath.Join(tmp, "blobs"),
		EnvelopeRoot:  filepath.Join(tmp, "envelopes"),
		LogDir:        filepath.Join(tmp, "events"),
		PendingRoot:   filepath.Join(tmp, "pending"),
		HarvestRoot:   filepath.Join(tmp, "harvest"),
		AgentsDir:     filepath.Join(tmp, "agents"),
		AgentBindRoot: filepath.Join(tmp, "agentbind"),
		Stderr:        &bytes.Buffer{},
	}
}

func withAgentDef(t *testing.T, agentsDir, agentType, frontmatter string) {
	t.Helper()
	writeAgentDef(t, agentsDir, agentType, frontmatter)
}

func TestMintOnPreToolUse_AllowsAndCreatesRow(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")

	opts.Payload = PreToolUsePayload{
		SessionID: "sess-1",
		ToolName:  "Agent",
		ToolUseID: "tu-1",
	}
	opts.Payload.ToolInput.SubagentType = "lean-worker"
	opts.Payload.ToolInput.Prompt = "find the widget factory"

	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnPreToolUse: %v", err)
	}
	if !result.Allowed {
		t.Fatalf("expected Allowed=true, got DenyReason=%q", result.DenyReason)
	}
	if result.EngagementID == "" {
		t.Fatal("expected a minted engagement id")
	}
	if !strings.Contains(result.UpdatedPrompt, result.HarvestPath) {
		t.Fatalf("UpdatedPrompt %q does not mention harvest path %q", result.UpdatedPrompt, result.HarvestPath)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.State != registry.StateInvoking {
		t.Fatalf("row.State = %s, want invoking", row.State)
	}
	if row.FenceBasis != fence.BasisApplied {
		t.Fatalf("row.FenceBasis = %s, want applied", row.FenceBasis)
	}
	if row.Tenure != "bounded" {
		t.Fatalf("row.Tenure = %s, want bounded (contracts §2.2.1: tier-2 tenure is never resumable)", row.Tenure)
	}
	if row.ParentEngagementID != nil {
		t.Fatalf("row.ParentEngagementID = %v, want nil (case 3 — the agent_id join is unverified, this implementation always mints a root)", *row.ParentEngagementID)
	}
	if !fence.IsComplete(row.Fence) {
		t.Fatalf("row.Fence is not a complete six-slat profile: %+v", row.Fence)
	}
	if row.Fence[fence.SlatFS].Mode != "readonly" || row.Fence[fence.SlatFS].Enforcement != fence.Enforced {
		t.Fatalf("row.Fence[fs] = %+v, want readonly/enforced for a Read/Grep/Glob-only agent", row.Fence[fence.SlatFS])
	}

	entry, err := popOldestPending(opts.PendingRoot, "sess-1", "lean-worker")
	if err != nil {
		t.Fatalf("popOldestPending: %v", err)
	}
	if entry == nil || entry.EngagementID != result.EngagementID {
		t.Fatalf("pending entry = %+v, want engagement %s", entry, result.EngagementID)
	}
}

func TestMintOnPreToolUse_PolicyRefusal(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "handoff-worker", "name: handoff-worker\ntools: Read, Write, Edit, Bash")

	policy := fence.Request{
		fence.SlatFS:       "live",
		fence.SlatLedger:   "write",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "inherit",
	}
	opts.Policy = &policy

	opts.Payload = PreToolUsePayload{SessionID: "sess-2", ToolName: "Agent", ToolUseID: "tu-2"}
	opts.Payload.ToolInput.SubagentType = "handoff-worker"
	opts.Payload.ToolInput.Prompt = "refactor the widget factory"

	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnPreToolUse: %v", err)
	}
	if result.Allowed {
		t.Fatal("expected Allowed=false under a services:deny policy against a Bash-capable agent")
	}
	if result.ErrorCode != "harness_policy_violation" {
		t.Fatalf("ErrorCode = %s, want harness_policy_violation", result.ErrorCode)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.State != registry.StateError {
		t.Fatalf("row.State = %s, want error", row.State)
	}
	if row.FenceBasis != fence.BasisRefusedCeiling {
		t.Fatalf("row.FenceBasis = %s, want refused_ceiling", row.FenceBasis)
	}

	entry, err := popOldestPending(opts.PendingRoot, "sess-2", "handoff-worker")
	if err != nil {
		t.Fatalf("popOldestPending: %v", err)
	}
	if entry != nil {
		t.Fatalf("expected no pending entry for a refused launch, got %+v", entry)
	}
}

func TestMintOnPreToolUse_UnresolvableAgentDefinitionDoesNotPanic(t *testing.T) {
	opts := testRoots(t)
	opts.Payload = PreToolUsePayload{SessionID: "sess-3", ToolName: "Agent", ToolUseID: "tu-3"}
	opts.Payload.ToolInput.SubagentType = "ghost"
	opts.Payload.ToolInput.Prompt = "do something"

	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnPreToolUse: %v", err)
	}
	if !result.Allowed {
		t.Fatalf("expected an unresolvable definition to fall back to an honor ceiling and allow (no policy set), got DenyReason=%q", result.DenyReason)
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if !fence.HasHonorSlat(row.Fence) {
		t.Fatal("expected an unresolvable agent definition to produce an all-honor fence")
	}
}

func TestMintOnPreToolUse_RequiresSubagentType(t *testing.T) {
	opts := testRoots(t)
	opts.Payload = PreToolUsePayload{SessionID: "sess-4"}
	if _, err := MintOnPreToolUse(opts); err == nil {
		t.Fatal("expected an error for a payload with no tool_input.subagent_type")
	}
}

func TestHarvestFilePath_Deterministic(t *testing.T) {
	a := HarvestFilePath("/tmp/harvest", "eng_abc")
	b := HarvestFilePath("/tmp/harvest", "eng_abc")
	if a != b {
		t.Fatalf("HarvestFilePath is not deterministic: %q vs %q", a, b)
	}
	if !strings.HasPrefix(a, "/tmp/harvest/") || !strings.HasSuffix(a, "eng_abc.result") {
		t.Fatalf("HarvestFilePath = %q, unexpected shape", a)
	}
}

func TestPendingQueue_FIFOAndFallback(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pending")

	if err := enqueuePending(root, "sess", PendingEntry{EngagementID: "eng_1", SubagentType: "typeA", HarvestPath: "p1"}); err != nil {
		t.Fatal(err)
	}
	if err := enqueuePending(root, "sess", PendingEntry{EngagementID: "eng_2", SubagentType: "typeB", HarvestPath: "p2"}); err != nil {
		t.Fatal(err)
	}

	got, err := popOldestPending(root, "sess", "typeB")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.EngagementID != "eng_2" {
		t.Fatalf("popOldestPending(typeB) = %+v, want eng_2", got)
	}

	got2, err := popOldestPending(root, "sess", "typeC-does-not-exist")
	if err != nil {
		t.Fatal(err)
	}
	if got2 == nil || got2.EngagementID != "eng_1" {
		t.Fatalf("popOldestPending(fallback) = %+v, want eng_1", got2)
	}

	got3, err := popOldestPending(root, "sess", "anything")
	if err != nil {
		t.Fatal(err)
	}
	if got3 != nil {
		t.Fatalf("expected an empty queue to return nil, got %+v", got3)
	}
}

func TestPendingQueue_MissingFileIsNotAnError(t *testing.T) {
	root := filepath.Join(t.TempDir(), "does-not-exist")
	got, err := popOldestPending(root, "sess", "typeA")
	if err != nil {
		t.Fatalf("expected no error for a missing pending file, got %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil for a missing pending file, got %+v", got)
	}
}

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func strPtr(s string) *string { return &s }

func TestMintOnPreToolUse_T1_BoundParentResolvesCase1(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "leaf", "name: leaf\ntools: Read")

	parentRow := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            "eng_00000000000000000000000001",
		Name:                    "harness-nester-000001",
		Verb:                    "harness",
		Seat:                    "harness",
		DriverTier:              "session",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Fence:                   fence.Profile{},
		FenceBasis:              fence.BasisApplied,
		CreatedAt:               "2026-08-08T00:00:00Z",
	}
	if err := registry.Create(opts.RegistryRoot, parentRow); err != nil {
		t.Fatalf("seed parent registry.Create: %v", err)
	}
	if err := Bind(opts.AgentBindRoot, "sess-bound", "agent-nester-1", "nester", parentRow.EngagementID); err != nil {
		t.Fatalf("seed Bind: %v", err)
	}

	opts.Payload = PreToolUsePayload{
		SessionID: "sess-bound",
		ToolName:  "Agent",
		ToolUseID: "tu-leaf-1",
		AgentID:   strPtr("agent-nester-1"),
		AgentType: strPtr("nester"),
	}
	opts.Payload.ToolInput.SubagentType = "leaf"
	opts.Payload.ToolInput.Prompt = "reply with MARKER_LEAF"

	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnPreToolUse: %v", err)
	}
	if !result.Allowed {
		t.Fatalf("expected Allowed=true, got DenyReason=%q", result.DenyReason)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.ParentEngagementID == nil || *row.ParentEngagementID != parentRow.EngagementID {
		t.Fatalf("row.ParentEngagementID = %v, want %s (case 1, resolved binding)", row.ParentEngagementID, parentRow.EngagementID)
	}

	stderr := opts.Stderr.(*bytes.Buffer).String()
	if strings.Contains(stderr, "no parent found") {
		t.Fatalf("unexpected unresolved-parent warning on a bound launch: %s", stderr)
	}
}

func TestMintOnPreToolUse_T2_UnboundAgentIDWarnsAndFallsToCase3(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "leaf", "name: leaf\ntools: Read")

	opts.Payload = PreToolUsePayload{
		SessionID: "sess-unbound",
		ToolName:  "Agent",
		ToolUseID: "tu-leaf-2",
		AgentID:   strPtr("agent-orphan-1"),
		AgentType: strPtr("nester"),
	}
	opts.Payload.ToolInput.SubagentType = "leaf"
	opts.Payload.ToolInput.Prompt = "reply with MARKER_LEAF"

	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnPreToolUse: %v", err)
	}
	if !result.Allowed {
		t.Fatalf("expected Allowed=true (unresolved parent is a warning, not a refusal), got DenyReason=%q", result.DenyReason)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.ParentEngagementID != nil {
		t.Fatalf("row.ParentEngagementID = %v, want nil (unresolvable binding falls to case 3)", *row.ParentEngagementID)
	}

	stderr := opts.Stderr.(*bytes.Buffer).String()
	if strings.TrimSpace(stderr) == "" {
		t.Fatal("expected a NON-EMPTY stderr warning for an unresolvable agent_id, got none")
	}
	if !strings.Contains(stderr, "no parent found") {
		t.Fatalf("stderr does not carry the expected unresolved-parent warning: %s", stderr)
	}
	if !strings.Contains(stderr, "agent-orphan-1") {
		t.Fatalf("stderr warning does not name the unresolved agent_id: %s", stderr)
	}
}

func TestMintOnPreToolUse_T3_NoAgentIDIsSilentCase3(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "leaf", "name: leaf\ntools: Read")

	opts.Payload = PreToolUsePayload{
		SessionID: "sess-root",
		ToolName:  "Agent",
		ToolUseID: "tu-leaf-3",
	}
	opts.Payload.ToolInput.SubagentType = "leaf"
	opts.Payload.ToolInput.Prompt = "reply with MARKER_LEAF"

	result, err := MintOnPreToolUse(opts)
	if err != nil {
		t.Fatalf("MintOnPreToolUse: %v", err)
	}
	if !result.Allowed {
		t.Fatalf("expected Allowed=true, got DenyReason=%q", result.DenyReason)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.ParentEngagementID != nil {
		t.Fatalf("row.ParentEngagementID = %v, want nil (case 3, no agent_id present)", *row.ParentEngagementID)
	}

	stderr := opts.Stderr.(*bytes.Buffer).String()
	if strings.Contains(stderr, "no parent found") {
		t.Fatalf("unexpected unresolved-parent warning when no agent_id was present: %s", stderr)
	}
}
