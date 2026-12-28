package status

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func statusJSONMap(t *testing.T, report *Report) map[string]interface{} {
	t.Helper()
	out, err := FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("FormatJSON is not JSON: %v\n%s", err, out)
	}
	return m
}

func TestDefaultListingCountsWhatItHidesByReason(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_idle1", registry.StateIdle, "")
	harvestRow(t, dir, "eng_idle2", registry.StateIdle, "2026-08-22T09:00:00Z")
	harvestRow(t, dir, "eng_retired", registry.StateRetired, "")
	harvestRow(t, dir, "eng_acked", registry.StateError, "2026-08-22T09:00:00Z")
	harvestRow(t, dir, "eng_fresh", registry.StateError, "")

	m := statusJSONMap(t, harvestQuery(t, dir, false))
	if rows := m["rows"].([]interface{}); len(rows) != 1 {
		t.Fatalf("the default filter changed: %d rows, want 1", len(rows))
	}
	hidden, _ := m["hidden_count"].(map[string]interface{})
	want := map[string]float64{"total": 4, "idle": 2, "retired": 1, "acknowledged": 1}
	for k, v := range want {
		if hidden[k] != v {
			t.Fatalf("hidden_count.%s = %v, want %v (%v)", k, hidden[k], v, hidden)
		}
	}
	if hidden["acknowledged"] != m["harvested_hidden"] {
		t.Fatalf("acknowledged must equal harvested_hidden: %v vs %v", hidden["acknowledged"], m["harvested_hidden"])
	}
	hint, _ := m["hint"].(string)
	if !strings.Contains(hint, "all=true") || !strings.Contains(hint, "peer_result") || !strings.HasPrefix(hint, "4 ") {
		t.Fatalf("hint must name the count and both ways in: %q", hint)
	}
	if _, has := m["state_fresh"]; has {
		t.Fatal("a populated registry is not fresh")
	}
}

func TestAllListingAndCleanListingCarryNoHint(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_idle", registry.StateIdle, "")
	if m := statusJSONMap(t, harvestQuery(t, dir, true)); m["hidden_count"] != nil || m["hint"] != nil {
		t.Fatalf("--all hides nothing, so it must not claim to: %v %v", m["hidden_count"], m["hint"])
	}
	clean := t.TempDir()
	harvestRow(t, clean, "eng_fresh", registry.StateError, "")
	if m := statusJSONMap(t, harvestQuery(t, clean, false)); m["hidden_count"] != nil || m["hint"] != nil {
		t.Fatalf("nothing hidden, so no hint: %v %v", m["hidden_count"], m["hint"])
	}
}

func TestEmptyRegistryReadsAsFreshNotBroken(t *testing.T) {
	m := statusJSONMap(t, harvestQuery(t, t.TempDir(), false))
	if m["state_fresh"] != true {
		t.Fatalf("an empty registry must say state_fresh: %v", m)
	}
	if hint, _ := m["hint"].(string); !strings.Contains(hint, "nothing has run") {
		t.Fatalf("fresh hint must explain event_log_missing: %q", hint)
	}
}
