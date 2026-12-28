package status

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func fixtureQuery(t *testing.T, lines string, ids ...string) *Report {
	t.Helper()
	dir := t.TempDir()
	if len(ids) == 0 {
		ids = []string{"eng_fix"}
	}
	for _, id := range ids {
		row := baseRow(id, registry.StateInvoking)
		row.CreatedAt = "2026-08-18T10:00:00Z"
		writeRow(t, dir, row)
	}
	logDir := writeEvents(t, dir, lines)

	report, err := Query(Options{
		RegistryRoot:    dir,
		LogDir:          logDir,
		IncludeTerminal: true,
		Now:             at(10, 0, 30),
		Probe:           func(int) bool { return true },
		Host:            "testhost",
	})
	if err != nil {
		t.Fatalf("Query: %v — a malformed log must degrade the read, never fail it", err)
	}
	return report
}

func snapByID(t *testing.T, r *Report, id string) Snapshot {
	t.Helper()
	for _, s := range r.Snapshots {
		if s.EngagementID == id {
			return s
		}
	}
	t.Fatalf("no snapshot for %s in %d snapshots", id, len(r.Snapshots))
	return Snapshot{}
}

func TestFixture_CorruptLinesAreCountedNotSilentlyDropped(t *testing.T) {
	lines := strings.Join([]string{
		eventLine("eng_fix", "engagement_started", "2026-08-18T10:00:01Z", nil),
		"{this is not json at all\n",
		eventLine("eng_fix", "tool_use_pre", "2026-08-18T10:00:02Z", toolData("bash", "tu_1", "pre", "ls")),
		`{"engagement_id":"eng_fix","event_type":` + "\n",
		eventLine("eng_fix", "tool_use_post", "2026-08-18T10:00:03Z", toolData("bash", "tu_1", "post", "ls")),
	}, "")

	report := fixtureQuery(t, lines)
	snap := snapByID(t, report, "eng_fix")

	if report.EventParseErrors != 2 {
		t.Errorf("EventParseErrors = %d, want 2 — a corrupt line that is not counted is a silent drop", report.EventParseErrors)
	}
	if snap.DecodedEventCount != 3 {
		t.Errorf("DecodedEventCount = %d, want 3 — the readable records around the damage must survive it", snap.DecodedEventCount)
	}
	if snap.Lifecycle.StartedAt != "2026-08-18T10:00:01Z" {
		t.Errorf("the lifecycle fold lost a record it could read: StartedAt = %q", snap.Lifecycle.StartedAt)
	}
	if len(snap.RecentCalls) != 1 {
		t.Errorf("RecentCalls = %d, want 1 — the pre/post pair straddling the damage must still join", len(snap.RecentCalls))
	}
}

func TestFixture_HostileEventTypeDoesNotReachTheLifecycleFold(t *testing.T) {
	lines := eventLine("eng_fix", "engagement_started\x1b[2J", "2026-08-18T10:00:01Z", nil)

	report := fixtureQuery(t, lines)
	snap := snapByID(t, report, "eng_fix")

	if snap.Lifecycle.StartedAt != "" {
		t.Fatalf("Lifecycle.StartedAt = %q — a hostile event_type reached the Family A fold", snap.Lifecycle.StartedAt)
	}
	if strings.Contains(snap.LastEventType, "\x1b") {
		t.Fatalf("an escape sequence crossed the boundary into LastEventType: %q", snap.LastEventType)
	}
	if report.EventFieldsRejected == 0 {
		t.Error("EventFieldsRejected = 0 — a rejection nothing counts is a boundary nothing observes")
	}
}

func TestFixture_InterruptedWriterLosesOnlyTheUnterminatedRecord(t *testing.T) {
	complete := strings.Join([]string{
		eventLine("eng_fix", "engagement_started", "2026-08-18T10:00:01Z", nil),
		eventLine("eng_fix", "lease_renewed", "2026-08-18T10:00:02Z", nil),
	}, "")

	partial := `{"engagement_id":"eng_fix","event_type":"engagement_captured","timestamp":"2026-08-18T10:00:03Z","writer_id":"w1","sequence_num`

	report := fixtureQuery(t, complete+partial)
	snap := snapByID(t, report, "eng_fix")

	if snap.DecodedEventCount != 2 {
		t.Errorf("DecodedEventCount = %d, want 2 — the complete records before the cut must all be read", snap.DecodedEventCount)
	}
	if snap.Lifecycle.LeaseRenewals != 1 {
		t.Errorf("LeaseRenewals = %d, want 1", snap.Lifecycle.LeaseRenewals)
	}
	if snap.Lifecycle.CapturedAt != "" {
		t.Errorf("CapturedAt = %q — the torn record was half-parsed; a partial line must never yield a field", snap.Lifecycle.CapturedAt)
	}
	if report.EventParseErrors != 1 {
		t.Errorf("EventParseErrors = %d, want 1 — the torn tail must be counted, not absorbed", report.EventParseErrors)
	}
}

func TestFixture_RotatedPrefixYieldsLowCountsNotInventedOnes(t *testing.T) {
	lines := strings.Join([]string{
		eventLine("eng_fix", "tool_use_post", "2026-08-18T10:00:20Z", toolData("bash", "tu_gone", "post", "ls")),
		eventLine("eng_fix", "engagement_captured", "2026-08-18T10:00:21Z", nil),
	}, "")

	report := fixtureQuery(t, lines)
	snap := snapByID(t, report, "eng_fix")

	if snap.Lifecycle.StartedAt != "" {
		t.Errorf("StartedAt = %q — a rotated-away start must read as absent, never be synthesized from CreatedAt", snap.Lifecycle.StartedAt)
	}
	if snap.Lifecycle.CapturedAt != "2026-08-18T10:00:21Z" {
		t.Errorf("CapturedAt = %q — the surviving suffix must still be read", snap.Lifecycle.CapturedAt)
	}
	if len(snap.RecentCalls) != 1 {
		t.Fatalf("RecentCalls = %d, want 1 — a post with no pre is still an observed call", len(snap.RecentCalls))
	}
	call := snap.RecentCalls[0]
	if call.StartedAt != "" {
		t.Errorf("RecentCalls[0].StartedAt = %q — the pre was rotated away; a start must not be invented", call.StartedAt)
	}
	if call.DurationKnown {
		t.Error("DurationKnown = true for a call whose start was rotated away — an unknowable duration must read as unknown")
	}
}

func TestFixture_MissingLogIsDistinctFromEmptyLog(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_fix", registry.StateInvoking))

	missing, err := Query(Options{
		RegistryRoot: dir, LogDir: filepath.Join(dir, "nothing-here"),
		IncludeTerminal: true, Now: at(10, 0, 30),
		Probe: func(int) bool { return true }, Host: "testhost",
	})
	if err != nil {
		t.Fatalf("Query (missing log): %v", err)
	}
	if !missing.EventLogMissing {
		t.Error("EventLogMissing = false when no log exists")
	}

	emptyReport := fixtureQuery(t, "")
	if emptyReport.EventLogMissing {
		t.Error("EventLogMissing = true for a log that exists and is empty — the two must stay distinguishable")
	}
	if emptyReport.EventParseErrors != 0 {
		t.Errorf("EventParseErrors = %d for an empty log, want 0", emptyReport.EventParseErrors)
	}
}

func TestFixture_LargeLedgerStaysBoundedAndSinglePass(t *testing.T) {
	if testing.Short() {
		t.Skip("large-ledger fixture: skipped under -short")
	}

	const records = 50000
	var b strings.Builder
	b.Grow(records * 220)
	b.WriteString(eventLine("eng_fix", "engagement_started", "2026-08-18T10:00:00Z", nil))
	for i := 0; i < records; i++ {
		ts := time.Date(2026, 8, 18, 10, 0, 1, 0, time.UTC).Add(time.Duration(i) * time.Millisecond)
		id := fmt.Sprintf("tu_%d", i)
		b.WriteString(eventLine("eng_fix", "tool_use_pre", ts.Format(time.RFC3339), toolData("bash", id, "pre", "ls")))
		b.WriteString(eventLine("eng_fix", "tool_use_post", ts.Add(time.Millisecond).Format(time.RFC3339), toolData("bash", id, "post", "ls")))
	}

	report := fixtureQuery(t, b.String())
	snap := snapByID(t, report, "eng_fix")

	if report.EventParseErrors != 0 {
		t.Errorf("EventParseErrors = %d on a well-formed large ledger", report.EventParseErrors)
	}
	if snap.DecodedEventCount != records*2+1 {
		t.Errorf("DecodedEventCount = %d, want %d — the whole ledger must be read", snap.DecodedEventCount, records*2+1)
	}

	if len(snap.RecentCalls) > recentCallLimit {
		t.Errorf("RecentCalls = %d, want <= %d — the projection must be bounded by the limit, not the ledger", len(snap.RecentCalls), recentCallLimit)
	}
	if len(snap.Warnings) > warningLimit {
		t.Errorf("Warnings = %d, want <= %d", len(snap.Warnings), warningLimit)
	}

	if snap.Lifecycle.LeaseRenewals != 0 {
		t.Errorf("LeaseRenewals = %d, want 0", snap.Lifecycle.LeaseRenewals)
	}
	if snap.Lifecycle.StartedAt != "2026-08-18T10:00:00Z" {
		t.Errorf("StartedAt = %q — the lifecycle fold lost the start under load", snap.Lifecycle.StartedAt)
	}
}

func TestFixture_ManyEngagementsShareOneScan(t *testing.T) {
	const engagements = 25
	ids := make([]string, 0, engagements)
	var b strings.Builder
	for i := 0; i < engagements; i++ {
		id := fmt.Sprintf("eng_fix_%02d", i)
		ids = append(ids, id)
		b.WriteString(eventLine(id, "engagement_started", "2026-08-18T10:00:01Z", nil))
		b.WriteString(eventLine(id, "lease_renewed", "2026-08-18T10:00:02Z", nil))
	}

	report := fixtureQuery(t, b.String(), ids...)

	if len(report.Snapshots) != engagements {
		t.Fatalf("Snapshots = %d, want %d", len(report.Snapshots), engagements)
	}
	for _, id := range ids {
		snap := snapByID(t, report, id)
		if snap.Lifecycle.StartedAt != "2026-08-18T10:00:01Z" {
			t.Errorf("%s: StartedAt = %q — one engagement's fold did not survive the shared scan", id, snap.Lifecycle.StartedAt)
		}
		if snap.Lifecycle.LeaseRenewals != 1 {
			t.Errorf("%s: LeaseRenewals = %d, want 1 — a shared scan must not cross-count between engagements", id, snap.Lifecycle.LeaseRenewals)
		}
	}
}

func TestFixture_EventsForUnknownEngagementsAreIgnored(t *testing.T) {
	lines := strings.Join([]string{
		eventLine("eng_fix", "engagement_started", "2026-08-18T10:00:01Z", nil),
		eventLine("eng_stranger", "lease_renewed", "2026-08-18T10:00:02Z", nil),
		eventLine("eng_stranger", "engagement_failed", "2026-08-18T10:00:03Z", nil),
	}, "")

	report := fixtureQuery(t, lines)
	snap := snapByID(t, report, "eng_fix")

	if snap.Lifecycle.LeaseRenewals != 0 {
		t.Errorf("LeaseRenewals = %d — another engagement's events were counted here", snap.Lifecycle.LeaseRenewals)
	}
	if snap.Lifecycle.FailurePresent {
		t.Error("FailurePresent = true — another engagement's failure was attributed to this row, which would put it in the attention pile for someone else's problem")
	}
	if snap.Disposition == DispositionNeedsYou {
		t.Error("Disposition = needs-you from a stranger's failure event")
	}
}

func TestFixture_StreamFileNameIsTheOneWeScan(t *testing.T) {
	dir := t.TempDir()
	logDir := writeEvents(t, dir, eventLine("eng_fix", "engagement_started", "2026-08-18T10:00:01Z", nil))

	if _, err := os.Stat(filepath.Join(logDir, pevent.StreamFile)); err != nil {
		t.Fatalf("fixture did not write %s: %v", pevent.StreamFile, err)
	}
}
