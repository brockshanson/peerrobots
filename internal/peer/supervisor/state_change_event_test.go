package supervisor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestEmitStateChangeUsesLaneAConst(t *testing.T) {
	logDir := t.TempDir()
	w, err := pevent.NewWriter(logDir, "sess", "run")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}

	evaluatedAt := time.Date(2026, 8, 12, 18, 5, 15, 0, time.UTC)
	if err := EmitStateChange(w, "eng_state", StateSuspect, StateIdle, evaluatedAt, 12345, true); err != nil {
		t.Fatalf("EmitStateChange: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(logDir, pevent.StreamFile))
	if err != nil {
		t.Fatalf("read event log: %v", err)
	}
	events := decodeJSONL(t, data)
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	ev := events[0]
	if ev["event_type"] != string(pevent.LeaseStateChanged) {
		t.Fatalf("event_type = %v, want %q", ev["event_type"], pevent.LeaseStateChanged)
	}
	evData, ok := ev["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("event has no data object: %+v", ev)
	}
	for _, field := range []string{"state", "previous_state", "evaluated_at", "pid", "pid_alive"} {
		if _, ok := evData[field]; !ok {
			t.Fatalf("data missing required field %q: %+v", field, evData)
		}
	}
	if evData["state"] != "suspect" {
		t.Fatalf("state = %v, want suspect", evData["state"])
	}
	if evData["previous_state"] != "idle" {
		t.Fatalf("previous_state = %v, want idle", evData["previous_state"])
	}
	if evData["pid_alive"] != true {
		t.Fatalf("pid_alive = %v, want true", evData["pid_alive"])
	}
}
