package status

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestO4ht_UsageGrowthUpdatesLastActivityAt(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_o4ht", registry.StateInvoking)
	row.CreatedAt = "2026-12-11T10:00:00Z"
	writeRow(t, dir, row)

	lines := eventLine("eng_o4ht", "tool_use_post", "2026-12-11T10:00:10Z", toolData("ls", "tu_1", "post", "ls")) +
		`{"engagement_id":"eng_o4ht","event_type":"turn_usage_observed","timestamp":"2026-12-11T10:00:30Z","writer_id":"w1","sequence_number":2,"data":{"turn":1,"source":"rollout"},"metrics":{"tokens_in":40,"tokens_out":5}}` + "\n" +
		`{"engagement_id":"eng_o4ht","event_type":"turn_usage_observed","timestamp":"2026-12-11T10:00:45Z","writer_id":"w1","sequence_number":3,"data":{"turn":1,"source":"rollout"},"metrics":{"tokens_in":40,"tokens_out":15}}` + "\n" +
		`{"engagement_id":"eng_o4ht","event_type":"turn_usage_observed","timestamp":"2026-12-11T10:00:50Z","writer_id":"w1","sequence_number":4,"data":{"turn":1,"source":"rollout"},"metrics":{"tokens_in":40,"tokens_out":15}}` + "\n" +
		eventLine("eng_o4ht", "lease_renewed", "2026-12-11T10:01:00Z", nil) +
		`{"engagement_id":"eng_o4ht","event_type":"lease_renewed","timestamp":"2026-12-11T10:01:05Z","writer_id":"w1","sequence_number":5,"metrics":{"tokens_in":999}}` + "\n"

	logDir := writeEvents(t, dir, lines)

	report, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_o4ht",
		Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 1, 10, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("Snapshots = %d, want 1", len(report.Snapshots))
	}
	got := report.Snapshots[0].LastActivityAt
	if got != "2026-12-11T10:00:45Z" {
		t.Fatalf("LastActivityAt = %q, want 2026-12-11T10:00:45Z (growing usage advances activity; flat usage and lease_renewed do not)", got)
	}

	rawJSON, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	var doc struct {
		Freshness struct {
			LastActivityAt string `json:"last_activity_at"`
		} `json:"freshness"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &doc); err != nil {
		t.Fatalf("unmarshal JSON: %v", err)
	}
	if doc.Freshness.LastActivityAt != "2026-12-11T10:00:45Z" {
		t.Fatalf("JSON freshness.last_activity_at = %q, want 2026-12-11T10:00:45Z", doc.Freshness.LastActivityAt)
	}
}

func TestO4ht_AgentMessageObservedUpdatesLastActivityAt(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_o4ht_msg", registry.StateInvoking)
	row.CreatedAt = "2026-12-11T10:00:00Z"
	writeRow(t, dir, row)

	lines := eventLine("eng_o4ht_msg", "tool_use_post", "2026-12-11T10:00:10Z", toolData("ls", "tu_1", "post", "ls")) +
		eventLine("eng_o4ht_msg", "agent_message_observed", "2026-12-11T10:00:40Z", map[string]interface{}{"sequence": 1, "bytes": 12}) +
		eventLine("eng_o4ht_msg", "lease_renewed", "2026-12-11T10:01:00Z", nil)

	logDir := writeEvents(t, dir, lines)

	report, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       logDir,
		EngagementID: "eng_o4ht_msg",
		Now:          func() time.Time { return time.Date(2026, 12, 11, 10, 1, 10, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if got := report.Snapshots[0].LastActivityAt; got != "2026-12-11T10:00:40Z" {
		t.Fatalf("LastActivityAt = %q, want 2026-12-11T10:00:40Z (agent_message_observed updates activity; lease_renewed does not)", got)
	}
}
