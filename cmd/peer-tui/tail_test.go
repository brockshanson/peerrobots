package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTailEventsWaitsForNewlineBeforeConsuming(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	ch := make(chan Event, 1)
	cmd := tailEvents(path, ch)
	go cmd()

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	line := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"agent_complete","agent_id":"claude","role_id":"peer","source":"claude-cli","data":{}}`

	// Write everything but the trailing newline, then give the poller
	// several intervals to (wrongly) consume the partial line.
	if _, err := f.WriteString(line); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-ch:
		t.Fatalf("tailEvents emitted an event from a line with no trailing "+
			"newline: %+v (CompleteLines is not being honored)", ev)
	case <-time.After(800 * time.Millisecond):
	}

	if _, err := f.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-ch:
		if ev.EventID != "550e8400-e29b-41d4-a716-446655440000" {
			t.Fatalf("got event_id %q, want the completed line's event_id", ev.EventID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tailEvents never emitted the event after its newline arrived")
	}
}
