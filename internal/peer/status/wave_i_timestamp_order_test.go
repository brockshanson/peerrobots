package status

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func waveIOrderedLine(typ, stamp, writer string, seq int) string {
	b, _ := json.Marshal(map[string]interface{}{"engagement_id": "eng_timestamp_order", "event_type": typ, "timestamp": stamp, "writer_id": writer, "sequence_number": seq})
	return string(b) + "\n"
}

func waveIOrderedQuery(t *testing.T, lines string) *Report {
	t.Helper()
	dir := t.TempDir()
	row := baseRow("eng_timestamp_order", registry.StateInvoking)
	writeRow(t, dir, row)
	logs := writeEvents(t, dir, lines)
	r, err := Query(Options{RegistryRoot: dir, LogDir: logs, EngagementID: row.EngagementID})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWaveITimestampChronology(t *testing.T) {
	for _, stamps := range [][2]string{
		{"2026-10-17T10:00:01.1Z", "2026-10-17T10:00:01.11Z"},
		{"2026-10-17T10:00:01Z", "2026-10-17T10:00:01.1Z"},
		{"2026-10-17T11:00:01+01:00", "2026-10-17T10:00:01.1Z"},
		{"2026-10-17T10:00:01.999999999Z", "2026-10-17T10:00:02Z"},
	} {
		for _, reverse := range []bool{false, true} {
			older := waveIOrderedLine("tool_use_pre", stamps[0], "writer", 100)
			newer := waveIOrderedLine("tool_use_post", stamps[1], "writer", 1)
			lines := older + newer
			if reverse {
				lines = newer + older
			}
			r := waveIOrderedQuery(t, lines)
			s := r.Snapshots[0]
			expected, _ := time.Parse(time.RFC3339Nano, stamps[1])
			want := expected.UTC().Format(time.RFC3339Nano)
			if s.LastEventType != "tool_use_post" || s.LastEventAt != want {
				t.Fatalf("chronological order lost: stamps=%v reverse=%v type=%s at=%s want=%s", stamps, reverse, s.LastEventType, s.LastEventAt, want)
			}
		}
	}
}

func TestWaveITimestampEqualInstantTies(t *testing.T) {
	const first = "2026-10-17T10:00:01.100Z"
	const second = "2026-10-17T11:00:01.1+01:00"
	for _, tc := range []struct {
		label, wa, wb string
		sa, sb        int
		want          string
	}{
		{"same writer higher later", "w", "w", 1, 2, "tool_use_post"},
		{"same writer lower later", "w", "w", 2, 1, "tool_use_pre"},
		{"same writer equal seq", "w", "w", 2, 2, "tool_use_pre"},
		{"different writers append", "w", "other", 100, 1, "tool_use_post"},
		{"absent writer append", "", "", 100, 1, "tool_use_post"},
	} {
		r := waveIOrderedQuery(t, waveIOrderedLine("tool_use_pre", first, tc.wa, tc.sa)+waveIOrderedLine("tool_use_post", second, tc.wb, tc.sb))
		if s := r.Snapshots[0]; s.LastEventType != tc.want || s.LastEventAt != "2026-10-17T10:00:01.1Z" {
			t.Fatalf("equal instant tie %s: type=%s timestamp=%s", tc.label, s.LastEventType, s.LastEventAt)
		}
	}
}

func TestWaveITimestampMalformedFallback(t *testing.T) {
	r := waveIOrderedQuery(t, waveIOrderedLine("tool_use_pre", "2026-10-17T10:00:01.1Z", "w", 1)+waveIOrderedLine("tool_use_post", "zzz_CANARY_TIMESTAMP", "w", 0))
	if s := r.Snapshots[0]; s.LastEventType != "tool_use_post" || s.LastEventAt != Unadmitted || r.EventFieldsRejected != 1 {
		t.Fatalf("existing malformed fallback changed: %+v rejects=%d", s, r.EventFieldsRejected)
	}
	for _, text := range allRenderings(t, r) {
		if strings.Contains(text, "CANARY") {
			t.Fatal("raw fallback key leaked")
		}
	}
}

func TestWaveIFreshnessChronologicalExtrema(t *testing.T) {
	for _, stamps := range [][2]string{
		{"2026-10-17T10:00:01.1Z", "2026-10-17T10:00:01.11Z"},
		{"2026-10-17T10:00:01Z", "2026-10-17T10:00:01.1Z"},
	} {
		snaps := []Snapshot{{LastEventAt: stamps[0], LeasePresent: true, LeaseExpiresAt: stamps[1]}, {LastEventAt: stamps[1], LeasePresent: true, LeaseExpiresAt: stamps[0]}}
		for _, reverse := range []bool{false, true} {
			if reverse {
				snaps[0], snaps[1] = snaps[1], snaps[0]
			}
			f := freshnessOf(snaps, time.Now())
			if f.LatestObservationAt != stamps[1] || f.LeaseExpiresAt != stamps[0] {
				t.Fatalf("freshness lexical extrema stamps=%v reverse=%v latest=%s lease=%s", stamps, reverse, f.LatestObservationAt, f.LeaseExpiresAt)
			}
		}
	}
}
