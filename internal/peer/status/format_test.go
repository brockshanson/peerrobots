package status

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestFormatTable_ShowsDispositionPile(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_aaa_recent", registry.StateIdle))
	writeRow(t, dir, baseRow("eng_zzz_needsyou", registry.StateError))

	report, err := Query(Options{
		RegistryRoot:    dir,
		LogDir:          filepath.Join(dir, "no-events-here"),
		IncludeTerminal: true,
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 2 {
		t.Fatalf("Snapshots = %d, want 2", len(report.Snapshots))
	}

	table := FormatTable(report)

	if !strings.Contains(table, "disposition") {
		t.Fatalf("FormatTable header is missing a disposition column:\n%s", table)
	}
	if !strings.Contains(table, string(DispositionNeedsYou)) {
		t.Errorf("FormatTable did not render the needs-you disposition:\n%s", table)
	}
	if !strings.Contains(table, string(DispositionRecent)) {
		t.Errorf("FormatTable did not render the recent disposition:\n%s", table)
	}

	needsYouIdx := strings.Index(table, "eng_zzz_needsyou")
	recentIdx := strings.Index(table, "eng_aaa_recent")
	if needsYouIdx == -1 || recentIdx == -1 {
		t.Fatalf("expected row ids missing from table:\n%s", table)
	}
	if needsYouIdx > recentIdx {
		t.Errorf("needs-you row must be grouped ahead of the recent row (attention pile first, per sample0160), got:\n%s", table)
	}
}

func TestFormatTable_ShowsRetireReason(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_cancelled", registry.StateRetired)
	reason := "cancelled"
	row.RetireReason = &reason
	writeRow(t, dir, row)

	report, err := Query(Options{
		RegistryRoot:    dir,
		LogDir:          filepath.Join(dir, "no-events-here"),
		IncludeTerminal: true,
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	table := FormatTable(report)
	if !strings.Contains(table, "retire_reason") || !strings.Contains(table, "cancelled") {
		t.Fatalf("FormatTable omitted the cancellation reason:\n%s", table)
	}
}

func TestFormatTableOrdersFinishedWorkByLastTurn(t *testing.T) {
	dir := t.TempDir()
	for id, stamp := range map[string]string{
		"eng_a_unknown":  "invalid",
		"eng_b_older":    "2026-08-12T03:00:00+02:00",
		"eng_c_newer":    "2026-08-12T01:00:00.1Z",
		"eng_d_tied":     "2026-08-11T19:00:00.100-06:00",
		"eng_e_provider": "invalid",
		"eng_z_unseen":   "2026-08-01T03:00:00Z",
	} {
		row := baseRow(id, registry.StateIdle)
		row.LastTurnAt = &stamp
		row.CreatedAt = "2026-07-01T00:00:00Z"
		if id == "eng_e_provider" {
			row.Timing = &registry.TurnTiming{Turn: 1, StartedAt: "2026-08-12T01:00:01Z", EndedAt: "2026-08-12T01:00:03Z"}
			row.Turns = 1
		}
		if id == "eng_z_unseen" {
			row.State = registry.StateError
		}
		writeRow(t, dir, row)
	}
	report, err := Query(Options{RegistryRoot: dir, LogDir: filepath.Join(dir, "missing"), IncludeTerminal: true})
	if err != nil {
		t.Fatal(err)
	}
	before, err := FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	table := FormatTable(report, true)
	at := -1
	for _, id := range []string{"eng_z_unseen", "eng_e_provider", "eng_c_newer", "eng_d_tied", "eng_b_older", "eng_a_unknown"} {
		i := strings.Index(table, id)
		if i <= at {
			t.Fatalf("missing or misplaced %s:\n%s", id, table)
		}
		at = i
	}
	after, err := FormatJSON(report)
	if err != nil || before != after {
		t.Fatal("human ordering changed cursor or wire order")
	}
}

func TestAFileNameCannotWriteItsOwnLine(t *testing.T) {
	name := "a\x1b[2J\u202e\npeer: x.txt"
	out := FormatDetail(&Report{Snapshots: []Snapshot{{Verb: "hire", ChangedPaths: []ChangedPath{{Path: name}, {Path: "é b.txt"}}}}}, true)
	if strings.ContainsAny(out, "\x1b\u202e") || strings.Contains(out, "\npeer: x") || !strings.Contains(out, "é b.txt\n") {
		t.Errorf("%q", out)
	}
}
