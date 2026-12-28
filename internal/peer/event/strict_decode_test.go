package event

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecodeEventStrictRejectsGenuinelyUnknownFields(t *testing.T) {
	line := []byte(`{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"engagement_started","agent_id":"orchestrator","role_id":"orchestrator","this_field_does_not_exist":"boom"}`)

	if _, err := DecodeEventStrict(line); err == nil {
		t.Fatal("decodeEventStrict silently accepted an unrecognized field; a v2 addition would half-read instead of failing loudly")
	}
}

func TestDecodeEventStrictAcceptsRealV2Fields(t *testing.T) {
	line := []byte(`{"schema_version":"2.0.0","event_id":"550e8400-e29b-41d4-a716-446655440000","timestamp":"2026-08-06T00:00:00Z","event_type":"engagement_started","agent_id":"orchestrator","role_id":"orchestrator","engagement_id":"eng_01jq4z8k7m3fa9x2vb6ncwe6ch","parent_engagement_id":"eng_01jq4z8k7m3fa9x2vb6ncwe5tr","harness_sha":"0123456789abcdef0123456789abcdef01234567","harness_gate_green":true,"data":{}}`)

	ev, err := DecodeEventStrict(line)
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

func TestDecodeEventStrictRoundTripsWriterID(t *testing.T) {
	line := []byte(`{"schema_version":"2.1.0","event_id":"550e8400-e29b-41d4-a716-446655440099","timestamp":"2026-08-12T00:00:00Z","event_type":"engagement_started","agent_id":"orchestrator","role_id":"orchestrator","writer_id":"w-12345-deadbeef","harness_sha":"0123456789abcdef0123456789abcdef01234567","harness_gate_green":true,"data":{}}`)

	ev, err := DecodeEventStrict(line)
	if err != nil {
		t.Fatalf("decodeEventStrict rejected a writer_id-bearing v2.1.0 event: %v", err)
	}
	if ev.WriterID != "w-12345-deadbeef" {
		t.Errorf("WriterID = %q, want w-12345-deadbeef", ev.WriterID)
	}
}

func TestDecodeEventStrictAgainstRealMergedStream(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	dirs := []string{filepath.Join(repoRoot, ".agents", "events")}
	var files []string
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".jsonl") {
				files = append(files, filepath.Join(dir, e.Name()))
			}
		}
	}
	if len(files) == 0 {
		t.Skip("no .agents/events/*.jsonl fixtures present in this checkout")
	}

	total, failed := 0, 0
	var firstErr error
	var firstLine string
	for _, fn := range files {
		raw, err := os.ReadFile(fn)
		if err != nil {
			t.Fatalf("read %s: %v", fn, err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			total++
			if _, err := DecodeEventStrict([]byte(line)); err != nil {
				failed++
				if firstErr == nil {
					firstErr = err
					firstLine = line
				}
			}
		}
	}

	if failed > 0 {
		t.Errorf("%d/%d real merged events failed strict decode (first: %v)\nline: %.200s", failed, total, firstErr, firstLine)
	}
}
