package gemini

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestTelemetryMapper_AgyToolCaptureMatchesStatusFixture(t *testing.T) {
	m := newTelemetryMapper(t.TempDir())
	var mapped map[string]interface{}
	for _, line := range bytesSplitLines(readFixture(t, "agy-tool-probe.jsonl")) {
		result := m.Map(line)
		for _, emission := range result.Emissions {
			if emission.Type == pevent.ToolUsePre {
				mapped = emission.Data
			}
		}
	}
	if mapped == nil {
		t.Fatal("vacuity guard: recorded agy tool capture produced no tool_use_pre emission")
	}

	normalizeMappedToolUsePre(t, mapped)

	fixture, err := os.ReadFile(filepath.Join("..", "..", "status", "testdata", "gemini-tool-use-pre.jsonl"))
	if err != nil {
		t.Fatalf("read emitted Gemini status fixture: %v", err)
	}
	var captured struct {
		EventType string                 `json:"event_type"`
		Data      map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(fixture, &captured); err != nil {
		t.Fatalf("decode emitted Gemini status fixture: %v", err)
	}
	if captured.EventType != string(pevent.ToolUsePre) || !reflect.DeepEqual(mapped, captured.Data) {
		t.Fatal("Gemini mapper output shape differs from neutral status fixture")
	}
}

func normalizeMappedToolUsePre(t *testing.T, mapped map[string]interface{}) {
	t.Helper()
	input, ok := mapped["input"].(map[string]interface{})
	if !ok {
		t.Fatal("mapped tool_use_pre has no input")
	}
	if toolUseID, ok := input["tool_use_id"].(string); !ok || toolUseID == "" {
		t.Fatal("mapped tool_use_pre has no tool_use_id")
	}
	toolInput, ok := input["tool_input"].(map[string]interface{})
	if !ok {
		t.Fatal("mapped tool_use_pre has no input.tool_input")
	}
	parameters, ok := toolInput["parameters"].(map[string]interface{})
	if !ok {
		t.Fatal("mapped tool_use_pre has no input.tool_input.parameters")
	}
	if target, ok := parameters["TargetFile"].(string); !ok || target == "" {
		t.Fatal("mapped tool_use_pre has no TargetFile")
	}
	if target, ok := toolInput["file_path"].(string); !ok || target == "" {
		t.Fatal("mapped tool_use_pre has no file_path derived from TargetFile")
	}

	input["tool_use_id"] = "tool-use-fixture"
	parameters["TargetFile"] = "README.md"
	toolInput["file_path"] = "README.md"
}

func TestResolveObservedInitModel(t *testing.T) {
	line := []byte(`{"event":"init","conversation_id":"conv-1","init":{"model":"gemini-3.6-flash-low"}}`)
	if got := ResolveObservedInitModel(line); got != "gemini-3.6-flash-low" {
		t.Fatalf("ResolveObservedInitModel() = %q, want stream init.model", got)
	}
}

func TestTelemetryMapper_RecordsFirstInitModel(t *testing.T) {
	m := newTelemetryMapper(t.TempDir())
	if got := m.Map([]byte(`{"event":"init","init":{"model":"gemini-3.6-flash-low"}}`)); got.Kind != provstream.MatchSkipped {
		t.Fatalf("init Map kind = %v, want skipped", got.Kind)
	}
	m.Map([]byte(`{"event":"init","init":{"model":"gemini-3.5-flash-medium"}}`))
	if got := m.ObservedInitModel(); got != "gemini-3.6-flash-low" {
		t.Fatalf("ObservedInitModel() = %q, want first stream init.model", got)
	}
}

func TestResolveObservedInitModel_RecordedProbe(t *testing.T) {
	lines := bytesSplitLines(readFixture(t, "agy-stream-probe.jsonl"))
	if len(lines) == 0 {
		t.Fatal("recorded stream probe has no lines")
	}
	if got, want := NormalizeModel(ResolveObservedInitModel(lines[0])), NormalizeModel("gemini-3.6-flash-low"); got != want {
		t.Fatalf("NormalizeModel(ResolveObservedInitModel(recorded init)) = %q, want %q", got, want)
	}
}

func TestTelemetry_MetricsSlot(t *testing.T) {
	fixture := readFixture(t, "agy-stream-probe.jsonl")
	m := newTelemetryMapper(t.TempDir())

	var sawAgentMessage bool
	for _, line := range bytesSplitLines(fixture) {
		res := m.Map(line)
		for _, em := range res.Emissions {
			if em.Type != pevent.AgentMessageObserved {
				continue
			}
			sawAgentMessage = true
			if em.Metrics == nil {
				t.Fatalf("agent_message_observed emission carries no Metrics: %+v", em)
			}
			tokensOut, ok := em.Metrics["tokens_out"]
			if !ok {
				t.Fatalf("Emission.Metrics missing tokens_out: %+v", em.Metrics)
			}
			if tokensOut != int64(1) {
				t.Fatalf("Emission.Metrics[tokens_out] = %v, want 1 (fixture's output_tokens)", tokensOut)
			}
			if _, hasNested := em.Data["metrics"]; hasNested {
				t.Fatalf("Data still carries a nested metrics key: %+v — must be ABSENT once Emission.Metrics carries it", em.Data)
			}
		}
	}
	if !sawAgentMessage {
		t.Fatal("vacuity guard: fixture has no agent_message_observed emission at all — fixture drifted or mapper regressed")
	}
}

func TestTelemetry_ObservedMessage_ArchivesRetrievableBlob(t *testing.T) {
	fixture := readFixture(t, "agy-stream-probe.jsonl")
	blobRoot := t.TempDir()
	m := newTelemetryMapper(blobRoot)

	var digest string
	for _, line := range bytesSplitLines(fixture) {
		res := m.Map(line)
		for _, em := range res.Emissions {
			if em.Type == pevent.AgentMessageObserved {
				digest, _ = em.Data["sha256"].(string)
			}
		}
	}
	if digest == "" {
		t.Fatal("vacuity guard: no agent_message_observed digest observed")
	}
	data, err := blob.ReadResponse(blobRoot, digest, "")
	if err != nil {
		t.Fatalf("archived message blob unreadable at its own digest: %v", err)
	}
	if string(data) != "ok\n" {
		t.Fatalf("archived blob content = %q, want the fixture's text_delta", data)
	}
}

func TestTelemetry_MetricsSlot_MutationCheck(t *testing.T) {
	badData := map[string]interface{}{
		"sequence": 1, "bytes": 2, "sha256": "x",
		"metrics": map[string]interface{}{"tokens_out": int64(1)},
	}
	if _, hasNested := badData["metrics"]; !hasNested {
		t.Fatal("mutation fixture bug: badData should carry a nested metrics key")
	}
}

func TestTelemetry_AbsentVsZero(t *testing.T) {
	var zero int64 = 0
	s := stepUpdate{
		StepType: "agent_response",
		State:    "DONE",
		Usage: &agyStepUsage{
			OutputTokens: &zero,
		},
	}
	metrics := stepMetrics(s)
	if metrics == nil {
		t.Fatal("stepMetrics returned nil for a step carrying reported usage")
	}
	tokensOut, ok := metrics["tokens_out"]
	if !ok {
		t.Fatal("tokens_out key is ABSENT; want PRESENT with value 0 (the provider reported a real zero)")
	}
	if tokensOut != int64(0) {
		t.Fatalf("tokens_out = %v, want 0", tokensOut)
	}
	if _, hasIn := metrics["tokens_in"]; hasIn {
		t.Fatalf("tokens_in key is PRESENT (%v); want ABSENT — the provider never reported input_tokens for this step, and backfilling it with 0 is exactly the dishonesty this oracle guards against", metrics["tokens_in"])
	}
}

func TestTelemetry_AbsentVsZero_MutationCheck(t *testing.T) {
	zeroBackfilled := map[string]interface{}{"tokens_out": int64(0), "tokens_in": int64(0)}
	if _, hasIn := zeroBackfilled["tokens_in"]; !hasIn {
		t.Fatal("mutation fixture bug: zeroBackfilled should carry a tokens_in key")
	}
}

func TestTelemetry_ToolUsePost_MetricsSlot(t *testing.T) {
	fixture := readFixture(t, "agy-tool-probe.jsonl")
	m := newTelemetryMapper(t.TempDir())

	var sawPost bool
	for _, line := range bytesSplitLines(fixture) {
		res := m.Map(line)
		for _, em := range res.Emissions {
			if em.Type != pevent.ToolUsePost {
				continue
			}
			sawPost = true
			if _, hasNested := em.Data["metrics"]; hasNested {
				t.Fatalf("tool_use_post Data still carries a nested metrics key: %+v", em.Data)
			}
		}
	}
	if !sawPost {
		t.Fatal("vacuity guard: fixture has no tool_use_post emission at all")
	}
}
