// running_usage_test.go pins the owner-reviewed codex-usage-polling fix at
// the reducer level: turn.completed fires once per invocation, but a
// resumed engagement accumulates MULTIPLE invocations (multiple turns)
// in one log, and within one invocation codex's rollout poller can emit
// several readings before the final turn_completed one. The reducer
// must sum ACROSS turns but keep only the LATEST reading WITHIN a turn.
package status

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestRunningUsage_LatestWithinTurn_SummedAcrossTurns(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_u1", registry.StateInvoking))
	lines := `{"engagement_id":"eng_u1","event_type":"turn_usage_observed","timestamp":"2026-12-11T10:00:00Z","data":{"turn":1,"source":"rollout"},"metrics":{"tokens_in":40,"tokens_out":5,"thinking_tokens":0,"cache_read_tokens":0}}
{"engagement_id":"eng_u1","event_type":"turn_usage_observed","timestamp":"2026-12-11T10:00:30Z","data":{"turn":1,"source":"rollout","quota":{"used_percent":0.5,"window_minutes":10080,"resets_at":1797629572}},"metrics":{"tokens_in":90,"tokens_out":12,"thinking_tokens":1,"cache_read_tokens":20}}
{"engagement_id":"eng_u1","event_type":"turn_usage_observed","timestamp":"2026-12-11T10:01:00Z","data":{"turn":1,"source":"turn_completed"},"metrics":{"tokens_in":100,"tokens_out":15,"thinking_tokens":2,"cache_read_tokens":25}}
{"engagement_id":"eng_u1","event_type":"turn_usage_observed","timestamp":"2026-12-11T10:30:00Z","data":{"turn":2,"source":"turn_completed"},"metrics":{"tokens_in":50,"tokens_out":8,"thinking_tokens":0,"cache_read_tokens":5}}
`
	logDir := writeEvents(t, dir, lines)

	report, err := Query(Options{RegistryRoot: dir, LogDir: logDir})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("Snapshots = %d, want 1", len(report.Snapshots))
	}
	u := report.Snapshots[0].RunningUsage
	if u == nil {
		t.Fatal("RunningUsage is nil")
	}
	if u.TokensIn != 150 || u.TokensOut != 23 || u.ThinkingTokens != 2 || u.CacheReadTokens != 30 {
		t.Fatalf("RunningUsage = %+v, want {150 23 2 30} (turn 1 latest-wins at 100/15/2/25, plus turn 2's 50/8/0/5)", u)
	}
	if u.Source != "turn_completed" {
		t.Fatalf("Source = %q, want turn_completed (the last-scanned reading overall)", u.Source)
	}
	if u.AsOf != "2026-12-11T10:30:00Z" {
		t.Fatalf("AsOf = %q, want the last reading's timestamp", u.AsOf)
	}
}

func TestRunningUsage_MissingTurnFallsBackToSummedOther(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_u2", registry.StateInvoking))
	lines := `{"engagement_id":"eng_u2","event_type":"turn_usage_observed","timestamp":"2026-12-11T10:00:00Z","data":{},"metrics":{"tokens_in":7,"tokens_out":1,"thinking_tokens":0,"cache_read_tokens":0}}
`
	logDir := writeEvents(t, dir, lines)
	report, err := Query(Options{RegistryRoot: dir, LogDir: logDir})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if report.EventFieldsRejected == 0 {
		t.Fatal("a turn_usage_observed line with no turn should count a rejection")
	}
	u := report.Snapshots[0].RunningUsage
	if u == nil || u.TokensIn != 7 || u.TokensOut != 1 {
		t.Fatalf("RunningUsage = %+v, want {7 1 0 0} — evidence kept, not discarded", u)
	}
}

func TestRunningUsage_GeminiStyleStepMetricsSumDirectly(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_u3", registry.StateInvoking))
	lines := `{"engagement_id":"eng_u3","event_type":"tool_use_post","timestamp":"2026-12-11T10:00:00Z","data":{"input":{"tool_name":"ls","tool_input":{},"tool_use_id":"t1"},"tool_info":{"tool_name":"ls","stage":"post"},"output":{}},"metrics":{"tokens_in":10,"tokens_out":2,"cache_write_tokens":7}}
{"engagement_id":"eng_u3","event_type":"agent_message_observed","timestamp":"2026-12-11T10:00:05Z","data":{"sequence":1,"bytes":4,"sha256":"0000000000000000000000000000000000000000000000000000000000000000"},"metrics":{"tokens_in":5,"tokens_out":1}}
`
	logDir := writeEvents(t, dir, lines)
	report, err := Query(Options{RegistryRoot: dir, LogDir: logDir})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	u := report.Snapshots[0].RunningUsage
	if u == nil || u.TokensIn != 15 || u.TokensOut != 3 || u.CacheWriteTokens == nil || *u.CacheWriteTokens != 7 {
		t.Fatalf("RunningUsage = %+v, want summed {15 3 0 0 7}", u)
	}
	if u.Source != "" {
		t.Fatalf("Source = %q, want empty — no source concept for gemini's per-step Metrics", u.Source)
	}
}

func TestRunningUsage_ClaudeStreamSnapshotsLatestWin(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_claude_stream", registry.StateInvoking))
	lines := `{"engagement_id":"eng_claude_stream","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:00:00Z","data":{"turn":1,"source":"stream"},"metrics":{"tokens_in":10,"tokens_out":3,"cache_read_tokens":4563,"cache_write_tokens":2109}}
{"engagement_id":"eng_claude_stream","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:00:01Z","data":{"turn":1,"source":"stream"},"metrics":{"tokens_in":10,"tokens_out":9,"cache_read_tokens":4563,"cache_write_tokens":2109}}
`
	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, lines)})
	if err != nil {
		t.Fatal(err)
	}
	u := report.Snapshots[0].RunningUsage
	if u == nil || u.TokensIn != 10 || u.TokensOut != 9 || u.CacheReadTokens != 4563 || u.CacheWriteTokens == nil || *u.CacheWriteTokens != 2109 || u.Source != "stream" {
		t.Fatalf("Claude stream snapshot total = %+v, want latest 10/9/4563/2109 source stream", u)
	}
}

func TestRunningUsage_PerTurnReadingUsesTimestampAndCompletionTieBreak(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_usage_per_turn_recency", registry.StateInvoking))
	lines := `{"engagement_id":"eng_usage_per_turn_recency","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:00:30Z","data":{"turn":1,"source":"turn_completed"},"metrics":{"tokens_in":100,"tokens_out":15}}
{"engagement_id":"eng_usage_per_turn_recency","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:00:00Z","data":{"turn":1,"source":"stream"},"metrics":{"tokens_in":40,"tokens_out":5}}
{"engagement_id":"eng_usage_per_turn_recency","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:00:30Z","data":{"turn":1,"source":"stream"},"metrics":{"tokens_in":80,"tokens_out":12}}
`
	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, lines)})
	if err != nil {
		t.Fatal(err)
	}
	u := report.Snapshots[0].RunningUsage
	if u == nil || u.TokensIn != 100 || u.TokensOut != 15 {
		t.Fatalf("per-turn reading = %+v, want final turn_completed reading at 100/15 despite stale and tied stream polls", u)
	}
}

func TestRunningUsage_CheckpointCreditsReachJSONAndDetail(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_usage_checkpoint", registry.StateInvoking))
	lines := `{"engagement_id":"eng_usage_checkpoint","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:00:00Z","data":{"turn":1,"source":"checkpoint"},"metrics":{"nano_aiu":35310000,"premium_requests":1}}
`
	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, lines)})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 || report.Snapshots[0].RunningUsage == nil {
		t.Fatalf("running usage = %+v", report.Snapshots)
	}
	usage := report.Snapshots[0].RunningUsage
	if usage.NanoAIU == nil || *usage.NanoAIU != 35310000 || usage.PremiumRequests == nil || *usage.PremiumRequests != 1 || usage.Source != "checkpoint" {
		t.Fatalf("running usage = %+v", usage)
	}

	raw, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	var wire struct {
		Rows []struct {
			RunningUsage struct {
				NanoAIU         *int64 `json:"nano_aiu"`
				PremiumRequests *int64 `json:"premium_requests"`
				Source          string `json:"source"`
			} `json:"running_usage"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(raw), &wire); err != nil {
		t.Fatalf("status JSON: %v\n%s", err, raw)
	}
	if len(wire.Rows) != 1 || wire.Rows[0].RunningUsage.NanoAIU == nil || *wire.Rows[0].RunningUsage.NanoAIU != 35310000 || wire.Rows[0].RunningUsage.PremiumRequests == nil || *wire.Rows[0].RunningUsage.PremiumRequests != 1 || wire.Rows[0].RunningUsage.Source != "checkpoint" {
		t.Fatalf("status JSON running_usage = %+v", wire.Rows)
	}
	if detail := FormatDetail(report); !strings.Contains(detail, "credits nano_aiu=35310000 premium_requests=1 (as reported by the agent, source checkpoint, running total)") {
		t.Fatalf("status detail omits checkpoint credit composition:\n%s", detail)
	}
	if detail := FormatDetail(report); strings.Contains(detail, "in=0") || strings.Contains(detail, "cache_write=0") {
		t.Fatalf("status detail invented unreported zero counters:\n%s", detail)
	}
}

func TestRunningUsage_CheckpointLatestAcrossResumedTurns(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_usage_resumed", registry.StateInvoking))
	lines := `{"engagement_id":"eng_usage_resumed","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:00:00Z","data":{"turn":1,"source":"checkpoint"},"metrics":{"nano_aiu":36100000,"premium_requests":1}}
{"engagement_id":"eng_usage_resumed","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:10:00Z","data":{"turn":2,"source":"checkpoint"},"metrics":{"nano_aiu":47346000,"premium_requests":2}}
`
	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, lines)})
	if err != nil {
		t.Fatal(err)
	}
	u := report.Snapshots[0].RunningUsage
	if u == nil || u.NanoAIU == nil || *u.NanoAIU != 47346000 || u.PremiumRequests == nil || *u.PremiumRequests != 2 {
		t.Fatalf("resumed checkpoint total = %+v, want latest 47346000/2", u)
	}
}

func TestRunningUsage_CheckpointUsesGreatestTurnThenTimestamp(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_usage_checkpoint_order", registry.StateInvoking))
	lines := `{"engagement_id":"eng_usage_checkpoint_order","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:20:00Z","data":{"turn":1,"source":"checkpoint"},"metrics":{"nano_aiu":36100000,"premium_requests":1}}
{"engagement_id":"eng_usage_checkpoint_order","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:10:00Z","data":{"turn":2,"source":"checkpoint"},"metrics":{"nano_aiu":47346000,"premium_requests":2}}
{"engagement_id":"eng_usage_checkpoint_order","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:05:00Z","data":{"turn":2,"source":"checkpoint"},"metrics":{"nano_aiu":40000000,"premium_requests":1}}
`
	report, err := Query(Options{RegistryRoot: dir, LogDir: writeEvents(t, dir, lines)})
	if err != nil {
		t.Fatal(err)
	}
	u := report.Snapshots[0].RunningUsage
	if u == nil || u.NanoAIU == nil || *u.NanoAIU != 47346000 || u.PremiumRequests == nil || *u.PremiumRequests != 2 || u.AsOf != "2026-12-12T10:10:00Z" {
		t.Fatalf("out-of-order checkpoint total = %+v, want turn 2 at 47,346,000/2 and as_of 10:10", u)
	}
}
