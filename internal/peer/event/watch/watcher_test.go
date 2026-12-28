package watch

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestReadEventsFromBuffersUnterminatedTrailingFragment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer f.Close()

	line := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"engagement_started","agent_id":"orchestrator","role_id":"orchestrator","harness_gate_green":true}` + "\n"

	splitAt := len(line) / 2
	first, second := line[:splitAt], line[splitAt:]

	if _, err := f.WriteString(first); err != nil {
		t.Fatalf("write first flush: %v", err)
	}

	var gotFirstPass []event.Event
	var parseErrsFirstPass []string
	offset, err := readEventsFrom(f, 0,
		func(e event.Event) { gotFirstPass = append(gotFirstPass, e) },
		func(l string, decErr error) { parseErrsFirstPass = append(parseErrsFirstPass, l) },
	)
	if err != nil {
		t.Fatalf("readEventsFrom (first pass): %v", err)
	}
	if len(gotFirstPass) != 0 {
		t.Fatalf("first pass decoded %d event(s) from an unterminated fragment, want 0", len(gotFirstPass))
	}
	if len(parseErrsFirstPass) != 0 {
		t.Fatalf("first pass reported %d parse error(s) for an unterminated fragment, want 0 (it must be buffered, not treated as a bad record)", len(parseErrsFirstPass))
	}
	if offset != 0 {
		t.Fatalf("offset advanced to %d past an unterminated fragment; only a newline may commit an offset", offset)
	}

	if _, err := f.WriteString(second); err != nil {
		t.Fatalf("write second flush: %v", err)
	}

	var gotSecondPass []event.Event
	offset, err = readEventsFrom(f, offset,
		func(e event.Event) { gotSecondPass = append(gotSecondPass, e) },
		func(l string, decErr error) {
			t.Fatalf("unexpected parse error on complete record: %v (line: %q)", decErr, l)
		},
	)
	if err != nil {
		t.Fatalf("readEventsFrom (second pass): %v", err)
	}
	if len(gotSecondPass) != 1 {
		t.Fatalf("second pass decoded %d event(s), want exactly 1 intact record", len(gotSecondPass))
	}
	if gotSecondPass[0].EventID != "550e8400-e29b-41d4-a716-446655440000" {
		t.Errorf("EventID = %q, want the full record's event_id (fragment must not be truncated)", gotSecondPass[0].EventID)
	}
	if offset != int64(len(line)) {
		t.Errorf("offset = %d, want %d (end of the complete line)", offset, len(line))
	}

	var gotThirdPass []event.Event
	if _, err := readEventsFrom(f, offset, func(e event.Event) { gotThirdPass = append(gotThirdPass, e) }, func(string, error) {}); err != nil {
		t.Fatalf("readEventsFrom (third pass): %v", err)
	}
	if len(gotThirdPass) != 0 {
		t.Fatalf("third pass decoded %d event(s) with no new data written, want 0", len(gotThirdPass))
	}
}

func TestWatcher_DuplicateEventIDNotDoubleCounted(t *testing.T) {
	dir := t.TempDir()
	writer, err := event.NewWriter(dir, "sess-duplicate", "run-duplicate")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	first, err := writer.Append("eng-duplicate", event.EngagementStarted, "agent", "role", nil)
	if err != nil {
		t.Fatalf("append first event: %v", err)
	}
	path := filepath.Join(dir, event.StreamFile)
	firstLine, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read first event line: %v", err)
	}
	second, err := writer.Append("eng-duplicate", event.EngagementCaptured, "agent", "role", nil)
	if err != nil {
		t.Fatalf("append second event: %v", err)
	}
	third, err := writer.Append("eng-duplicate", event.EngagementCaptured, "agent", "role", nil)
	if err != nil {
		t.Fatalf("append third event: %v", err)
	}
	fourth, err := writer.Append("eng-duplicate", event.EngagementCaptured, "agent", "role", nil)
	if err != nil {
		t.Fatalf("append fourth event: %v", err)
	}
	allLines, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read event lines: %v", err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatalf("clear writer output: %v", err)
	}

	w, err := NewWatcher(path, 2)
	if err != nil {
		t.Fatalf("NewWatcher: %v", err)
	}
	defer w.Stop()
	if err := w.openAndReadExisting(); err != nil {
		t.Fatalf("open empty event log: %v", err)
	}

	lines := append([]byte{}, firstLine...)
	lines = append(lines, allLines...)
	lines = append(lines, firstLine...)
	if err := os.WriteFile(path, lines, 0o644); err != nil {
		t.Fatalf("write duplicate physical records: %v", err)
	}
	w.readNewLines()

	backlog := w.Backlog()
	if len(backlog) != 2 || backlog[0].EventID != third.EventID || backlog[1].EventID != fourth.EventID {
		t.Fatalf("backlog event IDs = %#v, want the two most-recent unique IDs [%q %q]", backlog, third.EventID, fourth.EventID)
	}

	want := []string{first.EventID, second.EventID, third.EventID, fourth.EventID}
	for i, wantID := range want {
		select {
		case got := <-w.Events():
			if got.EventID != wantID {
				t.Fatalf("delivered event %d = %q, want %q", i, got.EventID, wantID)
			}
		default:
			t.Fatalf("delivered only %d events, want %d", i, len(want))
		}
	}
	select {
	case got := <-w.Events():
		t.Fatalf("duplicate event was broadcast: %q", got.EventID)
	default:
	}
	if got := w.Metrics().DuplicateEvents; got != 2 {
		t.Fatalf("DuplicateEvents = %d, want 2 for the immediate and post-eviction copies", got)
	}
}

func TestWatcher_TruncationResetsSeenEventIDs(t *testing.T) {
	dir := t.TempDir()
	writer, err := event.NewWriter(dir, "sess-truncate-dedup", "run-truncate-dedup")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	first, err := writer.Append("eng-truncate-dedup", event.EngagementStarted, "agent", "role", nil)
	if err != nil {
		t.Fatalf("append event: %v", err)
	}
	path := filepath.Join(dir, event.StreamFile)
	line, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read event line: %v", err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatalf("clear writer output: %v", err)
	}

	w, err := NewWatcher(path, 2)
	if err != nil {
		t.Fatalf("NewWatcher: %v", err)
	}
	defer w.Stop()
	if err := w.openAndReadExisting(); err != nil {
		t.Fatalf("open empty event log: %v", err)
	}

	if err := os.WriteFile(path, line, 0o644); err != nil {
		t.Fatalf("write first file: %v", err)
	}
	w.readNewLines()
	select {
	case got := <-w.Events():
		if got.EventID != first.EventID {
			t.Fatalf("first file EventID = %q, want %q", got.EventID, first.EventID)
		}
	default:
		t.Fatal("first file event was not delivered")
	}

	if err := os.Truncate(path, 0); err != nil {
		t.Fatalf("truncate event file: %v", err)
	}
	w.readNewLines()
	if err := os.WriteFile(path, line, 0o644); err != nil {
		t.Fatalf("write replacement file: %v", err)
	}
	w.readNewLines()
	select {
	case got := <-w.Events():
		if got.EventID != first.EventID {
			t.Fatalf("replacement file EventID = %q, want %q", got.EventID, first.EventID)
		}
	default:
		t.Fatal("replacement file event was suppressed by the prior file's seen set")
	}
	if got := w.Metrics().DuplicateEvents; got != 0 {
		t.Fatalf("DuplicateEvents = %d, want 0 across distinct file epochs", got)
	}
}

func TestWatcher_StartupReadDeduplicatesEventIDs(t *testing.T) {
	dir := t.TempDir()
	writer, err := event.NewWriter(dir, "sess-startup-duplicate", "run-startup-duplicate")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	first, err := writer.Append("eng-startup-duplicate", event.EngagementStarted, "agent", "role", nil)
	if err != nil {
		t.Fatalf("append first event: %v", err)
	}
	path := filepath.Join(dir, event.StreamFile)
	firstLine, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read first event line: %v", err)
	}
	second, err := writer.Append("eng-startup-duplicate", event.EngagementCaptured, "agent", "role", nil)
	if err != nil {
		t.Fatalf("append second event: %v", err)
	}
	allLines, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read event lines: %v", err)
	}
	secondLine := allLines[len(firstLine):]
	lines := append([]byte{}, firstLine...)
	lines = append(lines, firstLine...)
	lines = append(lines, secondLine...)
	if err := os.WriteFile(path, lines, 0o644); err != nil {
		t.Fatalf("write startup duplicate physical records: %v", err)
	}

	w, err := NewWatcher(path, 3)
	if err != nil {
		t.Fatalf("NewWatcher: %v", err)
	}
	defer w.Stop()
	if err := w.openAndReadExisting(); err != nil {
		t.Fatalf("openAndReadExisting: %v", err)
	}

	backlog := w.Backlog()
	if len(backlog) != 2 {
		t.Fatalf("startup backlog has %d events, want 2 after deduplicating first, first, second", len(backlog))
	}
	if backlog[0].EventID != first.EventID || backlog[1].EventID != second.EventID {
		t.Fatalf("startup backlog event IDs = [%q %q], want [%q %q]", backlog[0].EventID, backlog[1].EventID, first.EventID, second.EventID)
	}
}
