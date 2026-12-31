package status

import (
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func harvestRow(t *testing.T, dir, id string, state registry.State, harvestedAt string) {
	t.Helper()
	row := baseRow(id, state)
	row.CreatedAt = "2026-08-19T10:00:00Z"
	if state == registry.StateRetired {
		at := "2026-08-19T11:00:00Z"
		reason := "test"
		row.RetiredAt = &at
		row.RetireReason = &reason
	}
	if harvestedAt != "" {
		stamp := harvestedAt
		row.HarvestedAt = &stamp
	}
	writeRow(t, dir, row)
}

func harvestQuery(t *testing.T, dir string, includeTerminal bool) *Report {
	t.Helper()
	report, err := Query(Options{
		RegistryRoot:    dir,
		LogDir:          dir + "/no-events-here",
		IncludeTerminal: includeTerminal,
		Now:             func() time.Time { return time.Date(2026, 8, 22, 12, 0, 0, 0, time.UTC) },
		Probe:           func(int) bool { return true },
		Host:            "testhost",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	return report
}

func TestHarvestMovesAnErroredRowOutOfTheAttentionPile(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_err", registry.StateError, "")

	before := snapByID(t, harvestQuery(t, dir, true), "eng_err")
	if before.Disposition != DispositionNeedsYou {
		t.Fatalf("unacknowledged error: disposition = %q, want %q — deriveDisposition clause 2's rule that StateError is attention, not history, must survive this bead",
			before.Disposition, DispositionNeedsYou)
	}
	if before.Harvested {
		t.Fatal("unacknowledged row reports Harvested=true")
	}

	harvestRow(t, dir, "eng_err", registry.StateError, "2026-08-22T09:00:00Z")

	after := snapByID(t, harvestQuery(t, dir, true), "eng_err")
	if after.Disposition != DispositionRecent {
		t.Fatalf("acknowledged error: disposition = %q, want %q — the ack IS the answer to 'a human still has to decide something about this'",
			after.Disposition, DispositionRecent)
	}
	if after.Disposition.NeedsAttention() {
		t.Fatal("acknowledged row still reports NeedsAttention")
	}
	if !after.Harvested || after.HarvestedAt != "2026-08-22T09:00:00Z" {
		t.Fatalf("Harvested=%v HarvestedAt=%q, want true and the stored stamp", after.Harvested, after.HarvestedAt)
	}
}

func TestUnacknowledgedErrorsStayInTheAttentionPile(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_acked", registry.StateError, "2026-08-22T09:00:00Z")
	harvestRow(t, dir, "eng_fresh", registry.StateError, "")

	report := harvestQuery(t, dir, true)
	if got := snapByID(t, report, "eng_fresh").Disposition; got != DispositionNeedsYou {
		t.Fatalf("a fresh error alongside an acknowledged one: disposition = %q, want %q", got, DispositionNeedsYou)
	}
	if got := snapByID(t, report, "eng_acked").Disposition; got != DispositionRecent {
		t.Fatalf("the acknowledged one: disposition = %q, want %q", got, DispositionRecent)
	}
}

func TestHarvestedRowsLeaveTheDefaultListingAndAreCounted(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_acked1", registry.StateError, "2026-08-22T09:00:00Z")
	harvestRow(t, dir, "eng_acked2", registry.StateError, "2026-08-22T09:00:00Z")
	harvestRow(t, dir, "eng_fresh", registry.StateError, "")
	harvestRow(t, dir, "eng_idle_acked", registry.StateIdle, "2026-08-22T09:00:00Z")
	harvestRow(t, dir, "eng_idle_plain", registry.StateIdle, "")

	report := harvestQuery(t, dir, false)
	if len(report.Snapshots) != 1 || report.Snapshots[0].EngagementID != "eng_fresh" {
		var ids []string
		for _, s := range report.Snapshots {
			ids = append(ids, s.EngagementID)
		}
		t.Fatalf("default listing = %v, want only [eng_fresh]", ids)
	}
	if report.HarvestedHidden != 2 {
		t.Fatalf("HarvestedHidden = %d, want 2 (the two acked ERRORS only; idle rows are hidden by the default, not by the ack)", report.HarvestedHidden)
	}

	out := FormatTable(report)
	if !strings.Contains(out, "2 reviewed not shown: peer status --all") {
		t.Fatalf("FormatTable did not report the withheld rows:\n%s", out)
	}

	if got := len(harvestQuery(t, dir, true).Snapshots); got != 5 {
		t.Fatalf("--all listing has %d rows, want 5 — an acknowledged row is hidden, never dropped", got)
	}
}

func TestHarvestSuppressionIsNotSilenceWhenNothingIsAcked(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_fresh", registry.StateError, "")
	harvestRow(t, dir, "eng_idle", registry.StateIdle, "")

	report := harvestQuery(t, dir, false)
	if report.HarvestedHidden != 0 {
		t.Fatalf("HarvestedHidden = %d on a registry nobody acked, want 0", report.HarvestedHidden)
	}
	if strings.Contains(FormatTable(report), "withheld") {
		t.Fatal("FormatTable printed a withheld note with nothing withheld")
	}
}

func TestHarvestLeavesTheReconciliationLine(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_err", registry.StateError, "")

	line, ok := FormatReconcileLine(harvestQuery(t, dir, true))
	if !ok || !strings.Contains(line, "eng_err") {
		t.Fatalf("unacknowledged error is not named by the reconciliation line: ok=%v line=%q", ok, line)
	}

	harvestRow(t, dir, "eng_err", registry.StateError, "2026-08-22T09:00:00Z")

	line, ok = FormatReconcileLine(harvestQuery(t, dir, true))
	if ok {
		t.Fatalf("acknowledged error is still reported at session start: %q", line)
	}
}

func TestHarvestChangesTheStatusVersion(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_err", registry.StateError, "")
	before := harvestQuery(t, dir, true).StatusVersion

	harvestRow(t, dir, "eng_err", registry.StateError, "2026-08-22T09:00:00Z")
	after := harvestQuery(t, dir, true).StatusVersion

	if before == after {
		t.Fatalf("status_version unchanged (%s) across an acknowledgement — a poller holding this token would never learn the pile emptied", before)
	}

	harvestRow(t, dir, "eng_err", registry.StateError, "2026-08-22T10:00:00Z")
	if again := harvestQuery(t, dir, true).StatusVersion; again == after {
		t.Fatalf("status_version unchanged (%s) after a later acknowledgement, which changes nothing else", after)
	}
}

func TestHarvestedAtCrossesToJSONAndDetail(t *testing.T) {
	dir := t.TempDir()
	harvestRow(t, dir, "eng_err", registry.StateError, "2026-08-22T09:00:00Z")
	report := harvestQuery(t, dir, true)

	js, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	if !strings.Contains(js, `"harvested_at": "2026-08-22T09:00:00Z"`) {
		t.Fatalf("harvested_at absent from --json:\n%s", js)
	}
	if !strings.Contains(FormatDetail(report), "harvested_at:   2026-08-22T09:00:00Z") {
		t.Fatalf("harvested_at absent from the detail view:\n%s", FormatDetail(report))
	}

	plain := t.TempDir()
	harvestRow(t, plain, "eng_plain", registry.StateError, "")
	js, err = FormatJSON(harvestQuery(t, plain, true))
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	if strings.Contains(js, "harvested_at") {
		t.Fatalf("harvested_at key present on an unacknowledged row:\n%s", js)
	}
}
