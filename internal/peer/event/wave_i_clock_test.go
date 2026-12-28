package event

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestWaveIWriterPreservesSubsecondClock(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWriter(dir, "clock-session", "clock-run")
	if err != nil {
		t.Fatal(err)
	}
	times := []time.Time{time.Date(2026, 10, 17, 10, 0, 1, 100000000, time.FixedZone("offset", 3600)), time.Date(2026, 10, 17, 10, 0, 1, 375000000, time.FixedZone("offset", 3600))}
	calls := 0
	w.now = func() time.Time { v := times[calls]; calls++; return v }
	for _, kind := range []EventType{ToolUsePre, ToolUsePost} {
		if _, err := w.Append("eng_clock", kind, "codex", "reviewer", map[string]interface{}{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("actual producer ignored injected clock: calls=%d", calls)
	}
	f, err := os.Open(w.path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	var persisted [2]Event
	for i := range persisted {
		if err := dec.Decode(&persisted[i]); err != nil {
			t.Fatal(err)
		}
	}
	for i, e := range persisted {
		want := times[i].UTC().Format(time.RFC3339Nano)
		if e.Timestamp != want {
			t.Fatalf("actual persisted event lost clock precision: %q want %q", e.Timestamp, want)
		}
	}
	start, _ := time.Parse(time.RFC3339Nano, persisted[0].Timestamp)
	end, _ := time.Parse(time.RFC3339Nano, persisted[1].Timestamp)
	if end.Sub(start) != 275*time.Millisecond {
		t.Fatalf("persisted pair duration=%s", end.Sub(start))
	}
}

func TestWaveIWriterNilClockUsesWallTime(t *testing.T) {
	w, err := NewWriter(t.TempDir(), "clock-session", "clock-run")
	if err != nil {
		t.Fatal(err)
	}
	w.now = nil
	before := time.Now().UTC()
	ev, err := w.Append("eng_clock", ToolUsePre, "codex", "reviewer", map[string]interface{}{})
	if err != nil {
		t.Fatal(err)
	}
	after := time.Now().UTC()
	stamped, err := time.Parse(time.RFC3339Nano, ev.Timestamp)
	if err != nil || stamped.Before(before) || stamped.After(after) {
		t.Fatalf("nil-clock timestamp=%q bounds=%s..%s err=%v", ev.Timestamp, before, after, err)
	}
}
