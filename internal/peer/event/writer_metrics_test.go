package event

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/idgen"
)

func TestTelemetry_WriterPassthrough(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWriter(dir, "sess-sample0089", "run-sample0089")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}

	metrics := map[string]interface{}{
		"tokens_in":  int64(4699),
		"tokens_out": int64(1),
	}
	ev, err := w.AppendWithMetrics("eng-sample0089", AgentMessageObserved, "gemini", "consultant",
		map[string]interface{}{"sequence": 1, "bytes": 5, "sha256": strings.Repeat("a", 64)},
		metrics)
	if err != nil {
		t.Fatalf("AppendWithMetrics: %v", err)
	}
	if ev.Metrics == nil {
		t.Fatal("returned Event.Metrics is nil")
	}

	raw, err := os.ReadFile(filepath.Join(dir, StreamFile))
	if err != nil {
		t.Fatalf("read stream file: %v", err)
	}
	line := strings.TrimSpace(string(raw))
	if !strings.Contains(line, `"metrics":{`) {
		t.Fatalf("marshalled line has no top-level metrics object: %s", line)
	}
	if strings.Contains(line, `"data":{"bytes":5,"metrics"`) || strings.Contains(line, `"metrics":{"tokens_in":4699,"tokens_out":1},"sequence"`) {
		t.Fatalf("metrics appears nested inside data, not top-level: %s", line)
	}

	decoded, err := DecodeEventStrict(raw)
	if err != nil {
		t.Fatalf("DecodeEventStrict: %v", err)
	}
	if decoded.Metrics == nil {
		t.Fatal("DecodeEventStrict round-trip: Metrics is nil")
	}
	if got, ok := decoded.Metrics["tokens_in"].(float64); !ok || int64(got) != 4699 {
		t.Fatalf("decoded Metrics[tokens_in] = %v, want 4699", decoded.Metrics["tokens_in"])
	}
	if got, ok := decoded.Metrics["tokens_out"].(float64); !ok || int64(got) != 1 {
		t.Fatalf("decoded Metrics[tokens_out] = %v, want 1", decoded.Metrics["tokens_out"])
	}
}

func TestTelemetry_WriterPassthrough_NilMetricsOmitted(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWriter(dir, "sess-qz0b", "run-qz0b")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	if _, err := w.Append("eng-qz0b", ToolUsePre, "codex", "consultant", map[string]interface{}{"x": 1}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, StreamFile))
	if err != nil {
		t.Fatalf("read stream file: %v", err)
	}
	if strings.Contains(string(raw), `"metrics"`) {
		t.Fatalf("Append (no metrics) produced a line carrying a metrics key: %s", raw)
	}
}

func TestTelemetry_WriterPassthrough_MutationCheck(t *testing.T) {
	line := []byte(`{"schema_version":"2.6.0","event_id":"e","timestamp":"2026-09-03T00:00:00Z","session_id":"s","run_id":"r","event_type":"agent_message_observed","sequence_number":1,"project_dir":"/tmp","agent_id":"gemini","role_id":"consultant","harness_gate_green":false,"data":{}}`)
	decoded, err := DecodeEventStrict(line)
	if err != nil {
		t.Fatalf("DecodeEventStrict: %v", err)
	}
	if decoded.Metrics != nil {
		t.Fatal("mutation fixture bug: a line with no metrics key should decode to a nil Metrics map")
	}
}

var (
	eventIDShape      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	engagementIDShape = regexp.MustCompile(`^eng_[0-9a-z]{26}$`)
)

func TestEvent_ParentIDShapesAreDistinguishable(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWriter(dir, "sess-sample0136", "run-sample0136")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}

	ev, err := w.Append("eng-sample0136-root", AgentMessageObserved, "claude", "proposer",
		map[string]interface{}{"sequence": 1, "bytes": 1, "sha256": strings.Repeat("a", 64)})
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	eventID := ev.EventID

	engagementID, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("idgen.NewEngagementID: %v", err)
	}

	if !eventIDShape.MatchString(eventID) {
		t.Fatalf("event_id %q does not match the documented event_id shape", eventID)
	}
	if engagementIDShape.MatchString(eventID) {
		t.Fatalf("event_id %q unexpectedly matches the engagement_id shape too — ids are not distinguishable", eventID)
	}

	if !engagementIDShape.MatchString(engagementID) {
		t.Fatalf("engagement_id %q does not match the documented engagement_id shape", engagementID)
	}
	if eventIDShape.MatchString(engagementID) {
		t.Fatalf("engagement_id %q unexpectedly matches the event_id shape too — ids are not distinguishable", engagementID)
	}
}

func TestWriter_DelegationIDStampsEveryAppendAfterSet(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWriter(dir, "sess-dlg", "run-dlg")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	before, err := w.Append("eng-before", EngagementStarted, "peer", "ask", map[string]interface{}{})
	if err != nil {
		t.Fatalf("Append before SetWriterDelegationID: %v", err)
	}
	if before.DelegationID != "" {
		t.Fatalf("event appended before SetWriterDelegationID carries delegation_id %q, want empty", before.DelegationID)
	}
	w.SetWriterDelegationID("dlg_sample00000000000000000")
	after, err := w.Append("eng-after", EngagementStarted, "peer", "ask", map[string]interface{}{})
	if err != nil {
		t.Fatalf("Append after SetWriterDelegationID: %v", err)
	}
	if after.DelegationID != "dlg_sample00000000000000000" {
		t.Fatalf("event.DelegationID = %q, want the id SetWriterDelegationID was given", after.DelegationID)
	}

	raw, err := os.ReadFile(filepath.Join(dir, StreamFile))
	if err != nil {
		t.Fatalf("read stream file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}
	if strings.Contains(lines[0], `"delegation_id"`) {
		t.Fatalf("first line unexpectedly carries delegation_id on the wire: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"delegation_id":"dlg_sample00000000000000000"`) {
		t.Fatalf("second line missing delegation_id on the wire: %s", lines[1])
	}
}
