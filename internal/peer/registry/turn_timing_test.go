package registry

import (
	"strings"
	"testing"
	"time"
)

func TestTurnTimingKeepsWhatWasSeen(t *testing.T) {
	root := t.TempDir()
	const id = "eng_timing"
	if err := Create(root, &Row{EngagementID: id, State: StateInvoking}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	step := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	want := func(want *TurnTiming) {
		t.Helper()
		row, err := Load(root, id)
		if err != nil {
			t.Fatal(err)
		}
		if (row.Timing == nil) != (want == nil) || (want != nil && *row.Timing != *want) {
			t.Fatalf("timing = %+v, want %+v", row.Timing, want)
		}
	}

	step(RecordTurnFirstOutput(root, id, 1, at))
	step(RecordTurnEnded(root, id, 0, at))
	want(nil)

	step(RecordTurnStarted(root, id, 1, at))
	step(RecordTurnStarted(root, id, 1, at.Add(time.Minute)))
	want(&TurnTiming{Turn: 1, StartedAt: "2026-12-24T09:00:00.000Z"})

	step(RecordTurnEnded(root, id, 1, at.Add(time.Second)))
	step(RecordTurnEnded(root, id, 0, at.Add(time.Hour)))
	step(RecordTurnFirstOutput(root, id, 1, at.Add(time.Hour)))
	want(&TurnTiming{Turn: 1, StartedAt: "2026-12-24T09:00:00.000Z", EndedAt: "2026-12-24T09:00:01.000Z"})

	step(RecordTurnStarted(root, id, 2, at.Add(2*time.Second)))
	step(RecordTurnEnded(root, id, 1, at.Add(3*time.Second)))
	step(RecordTurnFirstOutput(root, id, 1, at.Add(3*time.Second)))
	step(RecordTurnStarted(root, id, 1, at.Add(3*time.Second)))
	want(&TurnTiming{Turn: 2, StartedAt: "2026-12-24T09:00:02.000Z"})
}

func TestLatestTimingNeverShowsAnEarlierTurnAsRunning(t *testing.T) {
	row := &Row{State: StateInvoking, Turns: 1, Timing: &TurnTiming{Turn: 1, StartedAt: "x"}}
	if got := row.LatestTiming(); got != nil {
		t.Fatalf("a nudge that has not started shows %+v", got)
	}
	row.State = StateIdle
	if got := row.LatestTiming(); got == nil || got.Turn != 1 {
		t.Fatalf("a finished turn shows %+v", got)
	}
	row.State, row.Turns = StateError, 2
	if got := row.LatestTiming(); got != nil {
		t.Fatalf("a new turn that never started inherited %+v", got)
	}
}

func TestRowsFromBeforeTimingStillLoad(t *testing.T) {
	row, err := DecodeStoredRow([]byte(`{"engagement_schema_version":"3.11.0","engagement_id":"eng_old","state":"idle","turns":1}`))
	if err != nil || row.Timing != nil || row.LatestTiming() != nil {
		t.Fatalf("row = %+v err = %v, want a row with no times", row, err)
	}
	data, err := EncodeStoredRow(row)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "timing") {
		t.Fatalf("an unseen time was written as a value: %s", data)
	}
}

func TestNewFieldsRaiseAnOlderRowsVersion(t *testing.T) {
	root := t.TempDir()
	version := func(id string) string {
		t.Helper()
		row, err := Load(root, id)
		if err != nil {
			t.Fatal(err)
		}
		return row.EngagementSchemaVersion
	}
	for _, id := range []string{"eng_older", "eng_untouched"} {
		if err := Create(root, &Row{EngagementSchemaVersion: "3.12.0", EngagementID: id, State: StateIdle}); err != nil {
			t.Fatal(err)
		}
		if _, err := Update(root, id, func(r *Row) error { r.State = StateInvoking; return nil }); err != nil {
			t.Fatal(err)
		}
		if got := version(id); got != "3.12.0" {
			t.Fatalf("a row without new fields became %s", got)
		}
	}
	if err := RecordTurnStarted(root, "eng_older", 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	if older, untouched := version("eng_older"), version("eng_untouched"); older != SchemaVersion || untouched != "3.12.0" {
		t.Errorf("versions = %s and %s", older, untouched)
	}
}
