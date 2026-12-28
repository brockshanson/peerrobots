package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestEventIsCanonicalAdapterEnvelope(t *testing.T) {
	if reflect.TypeOf(Event{}) != reflect.TypeOf(event.Event{}) {
		t.Fatal("cmd/peer-tui redeclares the event envelope instead of using " +
			"internal/peer/event.Event")
	}
}

// writeWriterMaxLine leaves exactly one on-disk line at the writer's public
// maximum. The calibration write and final write both use the real writer;
// a retry handles RFC3339Nano's variable-width fractional seconds.
func writeWriterMaxLine(t *testing.T, logDir, engagementID string) string {
	t.Helper()
	path := filepath.Join(logDir, event.StreamFile)
	for attempt := 0; attempt < 32; attempt++ {
		if attempt > 0 {
			if err := os.Truncate(path, 0); err != nil {
				t.Fatalf("clear prior boundary attempt: %v", err)
			}
		}
		w, err := event.NewWriter(logDir, "reader-cap-session", "reader-cap-run")
		if err != nil {
			t.Fatalf("NewWriter: %v", err)
		}
		if _, err := w.Append(engagementID, event.EngagementStarted, "agent", "role", map[string]interface{}{"payload": ""}); err != nil {
			t.Fatalf("calibration Append: %v", err)
		}
		base, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read calibration line: %v", err)
		}
		if len(base) == 0 || base[len(base)-1] != '\n' {
			t.Fatalf("calibration write is not one newline-terminated line: %d bytes", len(base))
		}
		if err := os.Truncate(path, 0); err != nil {
			t.Fatalf("truncate calibration line: %v", err)
		}
		payloadBytes := event.MaxLineBytes - (len(base) - 1)
		if _, err := w.Append(engagementID, event.EngagementStarted, "agent", "role", map[string]interface{}{"payload": strings.Repeat("x", payloadBytes)}); err != nil {
			t.Fatalf("boundary Append: %v", err)
		}
		line, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read boundary line: %v", err)
		}
		if len(line) == event.MaxLineBytes+1 && line[len(line)-1] == '\n' {
			return path
		}
	}
	t.Fatalf("writer did not produce a line of exactly MaxLineBytes = %d", event.MaxLineBytes)
	return ""
}

func TestLoadEventsFileReadsWriterMaxLine(t *testing.T) {
	path := writeWriterMaxLine(t, t.TempDir(), "eng_reader_cap")
	before := atomic.LoadInt64(&eventScanTruncated)
	events := loadEventsFile(path)
	if got := atomic.LoadInt64(&eventScanTruncated) - before; got != 0 {
		t.Fatalf("loadEventsFile reported scanner.Err() for a writer-max line: eventScanTruncated changed by %d", got)
	}
	if len(events) != 1 {
		t.Fatalf("loadEventsFile returned %d events, want 1 for a writer-max line", len(events))
	}
}

func TestLoadEventsFileKeepsTopLevelSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	line := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"agent_complete","agent_id":"claude","role_id":"peer","source":"claude-cli","data":{}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	evs := loadEventsFile(path)
	if len(evs) != 1 {
		t.Fatalf("loadEventsFile returned %d events for a line carrying top-level "+
			"source, want 1 (a real field should not cause the whole event to be "+
			"dropped, sample0011)", len(evs))
	}

	sourceField := reflect.ValueOf(evs[0]).FieldByName("Source")
	if !sourceField.IsValid() {
		t.Fatal("Event has no Source field")
	}
	if got := sourceField.String(); got != "claude-cli" {
		t.Errorf("Source = %q, want claude-cli", got)
	}
}

func TestDecodeEventStrictRejectsGenuinelyUnknownFields(t *testing.T) {
	line := []byte(`{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"engagement_started","agent_id":"orchestrator","role_id":"orchestrator","this_field_does_not_exist":"boom"}`)

	if _, err := event.DecodeEventStrict(line); err == nil {
		t.Fatal("decodeEventStrict silently accepted an unrecognized field")
	}
}

func TestDecodeEventStrictAcceptsRealV2Fields(t *testing.T) {
	line := []byte(`{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"engagement_started","agent_id":"orchestrator","role_id":"orchestrator","engagement_id":"eng_01jq4z8k7m3fa9x2vb6ncwe6ch","parent_engagement_id":"eng_01jq4z8k7m3fa9x2vb6ncwe5tr","harness_sha":"0123456789abcdef0123456789abcdef01234567","harness_gate_green":true,"data":{}}`)

	ev, err := event.DecodeEventStrict(line)
	if err != nil {
		t.Fatalf("decodeEventStrict rejected a schema-conformant v2 event: %v", err)
	}
	if ev.EngagementID != "eng_01jq4z8k7m3fa9x2vb6ncwe6ch" {
		t.Errorf("EngagementID = %q, want eng_01jq4z8k7m3fa9x2vb6ncwe6ch", ev.EngagementID)
	}
	if ev.ParentEngagementID != "eng_01jq4z8k7m3fa9x2vb6ncwe5tr" {
		t.Errorf("ParentEngagementID = %q, want eng_01jq4z8k7m3fa9x2vb6ncwe5tr", ev.ParentEngagementID)
	}
}

func TestLoadEventsFileToleratesRealMergedFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	line := `{"schema_version":"1.3.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"agent_response","agent_id":"claude","role_id":"peer_reviewer","persona_hash":"p_c79313d8b88d03f1","run_id":"run-1","sequence_number":2,"original_sequence_number":2,"parent_ids":[],"data":{"content":"hi"}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	evs := loadEventsFile(path)
	if len(evs) != 1 {
		t.Fatalf("loadEventsFile returned %d events, want 1 (a real merged-stream field should not be rejected)", len(evs))
	}
	if evs[0].OriginalSequenceNumber != 2 {
		t.Errorf("OriginalSequenceNumber = %d, want 2", evs[0].OriginalSequenceNumber)
	}
}

func TestLoadEventsFileAgainstRealMergedStream(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(repoRoot, ".agents", "events")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("no .agents/events fixtures present in this checkout")
	}

	total := 0
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lineCount := 0
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.TrimSpace(line) != "" {
				lineCount++
			}
		}
		evs := loadEventsFile(path)
		if len(evs) != lineCount {
			t.Errorf("%s: loadEventsFile returned %d events for %d non-empty lines — strict decode dropped real data", path, len(evs), lineCount)
		}
		total += lineCount
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if total == 0 {
		t.Skip("no non-empty lines found in .agents/events fixtures")
	}
}

func TestLoadEventsFileIncrementsDropCounter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	good := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"agent_complete","agent_id":"claude","role_id":"peer","data":{}}`
	bad := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440001","timestamp":"2026-08-06T00:00:01Z","event_type":"agent_complete","agent_id":"claude","role_id":"peer","this_field_does_not_exist":"boom","data":{}}`
	content := good + "\n" + bad + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	before := atomic.LoadInt64(&eventDropCount)
	evs := loadEventsFile(path)
	after := atomic.LoadInt64(&eventDropCount)

	if len(evs) != 1 {
		t.Fatalf("loadEventsFile returned %d events, want 1 (the well-formed line "+
			"must still load even though a sibling line is unrecognized)", len(evs))
	}
	if got := after - before; got != 1 {
		t.Errorf("eventDropCount increased by %d, want 1 (the unrecognized line "+
			"must be counted, not just logged to an invisible stderr)", got)
	}
}

func buildBigJSONLine(eventID string, minBytes int) string {
	prefix := `{"schema_version":"2.0.0","event_id":"` + eventID + `","timestamp":"2026-08-06T00:00:00Z","event_type":"agent_response","agent_id":"claude","role_id":"peer","data":{"content":"`
	suffix := `"}}`
	padLen := minBytes - len(prefix) - len(suffix)
	if padLen < 0 {
		padLen = 0
	}
	return prefix + strings.Repeat("x", padLen) + suffix
}

func TestLoadEventsFileHandlesRealisticOversizedLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	before1 := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440010","timestamp":"2026-08-06T00:00:00Z","event_type":"agent_complete","agent_id":"claude","role_id":"peer","data":{}}`
	big := buildBigJSONLine("550e8400-e29b-41d4-a716-446655440011", 300*1024) // > old 64 KiB default, < new 2 MiB cap
	after1 := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440012","timestamp":"2026-08-06T00:00:02Z","event_type":"agent_complete","agent_id":"claude","role_id":"peer","data":{}}`
	content := before1 + "\n" + big + "\n" + after1 + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	dropBefore := atomic.LoadInt64(&eventDropCount)
	truncBefore := atomic.LoadInt64(&eventScanTruncated)
	evs := loadEventsFile(path)
	dropAfter := atomic.LoadInt64(&eventDropCount)
	truncAfter := atomic.LoadInt64(&eventScanTruncated)

	if len(evs) != 3 {
		t.Fatalf("loadEventsFile returned %d events, want 3 (a 300 KiB line "+
			"must not truncate the file — it is within the 2 MiB buffer fixed "+
			"for sample0013, and the lines around it are otherwise valid)", len(evs))
	}
	if dropAfter != dropBefore {
		t.Errorf("eventDropCount changed by %d for a well-formed oversized line; "+
			"a big line is not a malformed line", dropAfter-dropBefore)
	}
	if truncAfter != truncBefore {
		t.Errorf("eventScanTruncated changed by %d; a 300 KiB line must fit the "+
			"2 MiB buffer without triggering ErrTooLong", truncAfter-truncBefore)
	}
}

func TestLoadEventsFileMarksTruncationWhenBufferTrulyExceeded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	before1 := `{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440020","timestamp":"2026-08-06T00:00:00Z","event_type":"agent_complete","agent_id":"claude","role_id":"peer","data":{}}`
	huge := buildBigJSONLine("550e8400-e29b-41d4-a716-446655440021", 3*1024*1024) // > 2 MiB cap
	content := before1 + "\n" + huge + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	truncBefore := atomic.LoadInt64(&eventScanTruncated)
	evs := loadEventsFile(path)
	truncAfter := atomic.LoadInt64(&eventScanTruncated)

	if len(evs) != 1 {
		t.Fatalf("loadEventsFile returned %d events, want 1 (the line before "+
			"the oversized one must still load)", len(evs))
	}
	if got := truncAfter - truncBefore; got != 1 {
		t.Errorf("eventScanTruncated increased by %d, want 1 (a line beyond "+
			"even the fixed buffer cap must be visibly flagged as a truncation, "+
			"not silently dropped the way sample0013 found it)", got)
	}
}
