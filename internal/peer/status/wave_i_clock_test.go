package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestWaveIActualWriterFeedsPreciseStatus(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_clock_status", registry.StateInvoking)
	writeRow(t, dir, row)
	logDir := filepath.Join(dir, "events")
	w, err := pevent.NewWriter(logDir, "session", "run")
	if err != nil {
		t.Fatal(err)
	}
	summary := map[string]interface{}{"binary": "rg", "argc": 2}
	pre := toolData("rg", "clock-call", "pre", "CANARY_RAW")
	pre["command_summary"] = summary
	post := toolData("rg", "clock-call", "post", "CANARY_RAW")
	post["command_summary"] = summary
	post["exit_code"] = 0
	if _, err := w.Append(row.EngagementID, pevent.ToolUsePre, "codex", "reviewer", pre); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := w.Append(row.EngagementID, pevent.ToolUsePost, "codex", "reviewer", post); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(logDir, pevent.StreamFile))
	if err != nil {
		t.Fatal(err)
	}
	var stamps []time.Time
	hasFraction := false
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e pevent.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		ts, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil {
			t.Fatal(err)
		}
		if ts.Nanosecond() != 0 {
			hasFraction = true
		}
		stamps = append(stamps, ts)
	}
	if !hasFraction {
		t.Fatal("real producer rounded both timestamps to seconds")
	}
	if len(stamps) != 2 {
		t.Fatalf("persisted events=%d", len(stamps))
	}
	expected := stamps[1].Sub(stamps[0]).Milliseconds()
	if expected < 1 {
		t.Fatalf("positive duration control failed: %dms", expected)
	}
	r, err := Query(Options{RegistryRoot: dir, LogDir: logDir, EngagementID: row.EngagementID})
	if err != nil {
		t.Fatal(err)
	}
	c := r.Snapshots[0].RecentCalls[0]
	if !c.DurationKnown || c.DurationMilliseconds != expected || c.DurationSeconds != int(expected/1000) || c.CommandBinary != "rg" || c.Outcome != "exit_zero" {
		t.Fatalf("actual Writer->Query=%+v, persisted duration=%dms", c, expected)
	}
}
