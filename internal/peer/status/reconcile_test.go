package status

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func reconcileReport(rows ...Snapshot) *Report {
	return &Report{Snapshots: rows}
}

func reconcileRow(id string, d Disposition) Snapshot {
	return Snapshot{EngagementID: id, Verb: "hire", Seat: "codex", Disposition: d}
}

func TestReconcileLineIsSilentWhenNothingIsOpen(t *testing.T) {
	for _, tc := range []struct {
		name   string
		report *Report
	}{
		{"empty registry", reconcileReport()},
		{"only finished runs", reconcileReport(
			reconcileRow("eng_done_a", DispositionRecent),
			reconcileRow("eng_done_b", DispositionRecent),
		)},
		{"an unchanged report has no rows to speak for", &Report{Unchanged: true}},
		{"no report at all", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, ok := FormatReconcileLine(tc.report)
			if ok || line != "" {
				t.Fatalf("FormatReconcileLine = (%q, %v), want silence", line, ok)
			}
		})
	}
}

func TestReconcileLineNamesWhatIsStillOpen(t *testing.T) {
	line, ok := FormatReconcileLine(reconcileReport(
		reconcileRow("eng_running", DispositionActive),
		reconcileRow("eng_finished", DispositionRecent),
		reconcileRow("eng_wants_you", DispositionNeedsYou),
	))
	if !ok {
		t.Fatal("FormatReconcileLine reported nothing open while two rows were open")
	}
	if strings.Count(line, "\n") != 0 {
		t.Errorf("the reconciliation line is not one line: %q", line)
	}
	if strings.Contains(line, "eng_finished") {
		t.Errorf("a terminal row reached the line, which is the backlog-noise defect: %q", line)
	}
	for _, want := range []string{"eng_running", "eng_wants_you", "peer status"} {
		if !strings.Contains(line, want) {
			t.Errorf("line is missing %q: %q", want, line)
		}
	}
	if strings.Index(line, "eng_wants_you") > strings.Index(line, "eng_running") {
		t.Errorf("the needs-you row did not lead the named list: %q", line)
	}
}

func TestReconcileLineIsBoundedByTheBacklog(t *testing.T) {
	var rows []Snapshot
	for _, id := range []string{"eng_1", "eng_2", "eng_3", "eng_4", "eng_5"} {
		rows = append(rows, reconcileRow(id, DispositionActive))
	}
	line, ok := FormatReconcileLine(reconcileReport(rows...))
	if !ok {
		t.Fatal("FormatReconcileLine reported nothing open while five rows were open")
	}
	named := 0
	for _, r := range rows {
		if strings.Contains(line, r.EngagementID) {
			named++
		}
	}
	if named != reconcileNamedLimit {
		t.Errorf("line named %d engagements, want the cap of %d: %q", named, reconcileNamedLimit, line)
	}
	if !strings.Contains(line, "+2 more") {
		t.Errorf("the truncated remainder was not counted, so the line understates the backlog: %q", line)
	}
	if !strings.Contains(line, "5 running") {
		t.Errorf("the total is not exact: %q", line)
	}
}

func TestReconcileLineLeadsWithLiveWorkNotTheErrorBacklog(t *testing.T) {
	rows := []Snapshot{}
	for _, id := range []string{"eng_old_1", "eng_old_2", "eng_old_3", "eng_old_4"} {
		row := reconcileRow(id, DispositionNeedsYou)
		row.State = registry.StateError
		rows = append(rows, row)
	}
	lost := reconcileRow("eng_the_one_that_matters", DispositionNeedsYou)
	lost.State = registry.StateInvoking
	rows = append(rows, lost)

	line, ok := FormatReconcileLine(reconcileReport(rows...))
	if !ok {
		t.Fatal("FormatReconcileLine reported nothing open")
	}
	if !strings.Contains(line, "eng_the_one_that_matters") {
		t.Fatalf("the one unaccounted-for run was not named — this is the whole bead: %q", line)
	}
	for _, dead := range []string{"eng_old_1", "eng_old_2", "eng_old_3", "eng_old_4"} {
		if strings.Contains(line, dead) {
			t.Errorf("an errored backlog row was named while live work existed: %q", line)
		}
	}
	if !strings.Contains(line, "1 running or lost") || !strings.Contains(line, "4 failed and unread") {
		t.Errorf("the two piles are not counted separately: %q", line)
	}
}

func TestReconcileLineNamesTheBacklogWhenThatIsAllThereIs(t *testing.T) {
	row := reconcileRow("eng_only_error", DispositionNeedsYou)
	row.State = registry.StateError
	line, ok := FormatReconcileLine(reconcileReport(row))
	if !ok {
		t.Fatal("an untriaged errored row is still open work and must be reported")
	}
	if !strings.Contains(line, "eng_only_error") {
		t.Errorf("the backlog was not named with nothing live to name instead: %q", line)
	}
}
