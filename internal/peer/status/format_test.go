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
