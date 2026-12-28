package status

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func dispFixture(t *testing.T, state registry.State, lease *supervisor.Lease, now func() time.Time, lines string) Snapshot {
	t.Helper()
	dir := t.TempDir()
	row := baseRow("eng_disp", state)
	row.CreatedAt = "2026-08-18T10:00:00Z"
	writeRow(t, dir, row)
	if lease != nil {
		writeLease(t, dir, "eng_disp", lease)
	}

	logDir := filepath.Join(dir, "no-events-here")
	if lines != "" {
		logDir = writeEvents(t, dir, lines)
	}

	report, err := Query(Options{
		RegistryRoot:    dir,
		LogDir:          logDir,
		IncludeTerminal: true,
		Now:             now,
		Probe:           func(int) bool { return true },
		Host:            "testhost",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("fixture produced %d snapshots, want exactly 1", len(report.Snapshots))
	}
	return report.Snapshots[0]
}

func liveLease() *supervisor.Lease {
	return &supervisor.Lease{
		Pid:            os.Getpid(),
		Host:           "testhost",
		RenewedAt:      "2026-08-18T10:00:00Z",
		LeaseExpiresAt: "2026-08-18T23:00:00Z",
		RenewalCount:   3,
	}
}

func TestDisposition_ActiveWhenLeaseHealthyAndStreamMoving(t *testing.T) {
	snap := dispFixture(t, registry.StateInvoking, liveLease(), at(10, 0, 30),
		eventLine("eng_disp", "tool_use_pre", "2026-08-18T10:00:20Z", toolData("bash", "tu_1", "pre", "ls")))

	if snap.Disposition != DispositionActive {
		t.Fatalf("Disposition = %q, want %q — a non-terminal row with a live lease and a 10s-old event is the plain active case",
			snap.Disposition, DispositionActive)
	}
	if snap.Disposition.NeedsAttention() {
		t.Fatal("an active engagement must not land in the attention pile")
	}
	if snap.Disposition.Terminal() {
		t.Fatal("an active engagement is not terminal")
	}
}

func TestDisposition_StaleWhenSilenceCrossesTheDriversOwnThreshold(t *testing.T) {
	quiet := at(10, 0, 20+staleSilenceSeconds+1)
	snap := dispFixture(t, registry.StateInvoking, liveLease(), quiet,
		eventLine("eng_disp", "tool_use_pre", "2026-08-18T10:00:20Z", toolData("bash", "tu_1", "pre", "ls")))

	if !snap.SecondsSinceLastEventKnown {
		t.Fatal("fixture is not exercising the silence clock")
	}
	if snap.Disposition != DispositionStale {
		t.Fatalf("Disposition = %q, want %q after %ds of silence (threshold %ds)",
			snap.Disposition, DispositionStale, snap.SecondsSinceLastEvent, staleSilenceSeconds)
	}
	if snap.Disposition.NeedsAttention() {
		t.Fatal("a quiet run must not be promoted to needs-you — that is how the attention pile stops being read")
	}
}

func TestDisposition_JustUnderTheThresholdIsStillActive(t *testing.T) {
	nearly := at(10, 0, 20+staleSilenceSeconds-1)
	snap := dispFixture(t, registry.StateInvoking, liveLease(), nearly,
		eventLine("eng_disp", "tool_use_pre", "2026-08-18T10:00:20Z", toolData("bash", "tu_1", "pre", "ls")))

	if snap.Disposition != DispositionActive {
		t.Fatalf("Disposition = %q at %ds of silence, want %q — one second under the %ds threshold must not be stale",
			snap.Disposition, snap.SecondsSinceLastEvent, DispositionActive, staleSilenceSeconds)
	}
}

func TestDisposition_AbandonedAndSuspectLeasesNeedYou(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lease *supervisor.Lease
		probe func(int) bool
		want  supervisor.LeaseState
	}{
		{
			name: "suspect",
			lease: &supervisor.Lease{
				Pid: os.Getpid(), Host: "testhost",
				RenewedAt:      "2026-08-18T10:00:00Z",
				LeaseExpiresAt: "2026-08-18T10:00:05Z",
			},
			probe: func(int) bool { return true },
			want:  supervisor.StateSuspect,
		},
		{
			name: "abandoned",
			lease: &supervisor.Lease{
				Pid: 999999, Host: "testhost",
				RenewedAt:      "2026-08-18T10:00:00Z",
				LeaseExpiresAt: "2026-08-18T10:00:05Z",
			},
			probe: func(int) bool { return false },
			want:  supervisor.StateAbandoned,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			row := baseRow("eng_disp", registry.StateInvoking)
			row.CreatedAt = "2026-08-18T10:00:00Z"
			writeRow(t, dir, row)
			writeLease(t, dir, "eng_disp", tc.lease)
			logDir := writeEvents(t, dir,
				eventLine("eng_disp", "tool_use_pre", "2026-08-18T10:00:01Z", toolData("bash", "tu_1", "pre", "ls")))

			report, err := Query(Options{
				RegistryRoot: dir, LogDir: logDir, IncludeTerminal: true,
				Now: at(10, 0, 30), Probe: tc.probe, Host: "testhost",
			})
			if err != nil {
				t.Fatalf("Query: %v", err)
			}
			snap := report.Snapshots[0]
			if snap.LeaseState != tc.want {
				t.Fatalf("fixture produced LeaseState %q, want %q — the ladder is not being exercised", snap.LeaseState, tc.want)
			}
			if snap.Disposition != DispositionNeedsYou {
				t.Fatalf("Disposition = %q for a %s lease, want %q", snap.Disposition, tc.want, DispositionNeedsYou)
			}
			if !snap.Disposition.NeedsAttention() {
				t.Fatal("NeedsAttention must agree with the classifier it is a helper for")
			}
		})
	}
}

func TestDisposition_TerminalRowsSplitByWhetherTheyFailed(t *testing.T) {
	for _, tc := range []struct {
		state registry.State
		want  Disposition
		why   string
	}{
		{registry.StateIdle, DispositionRecent, "a run that finished is history, not a question"},
		{registry.StateRetired, DispositionRecent, "a retired row is history too"},
		{registry.StateError, DispositionNeedsYou, "error is the one terminal state a human still has to decide about"},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			snap := dispFixture(t, tc.state, nil, at(10, 0, 30),
				eventLine("eng_disp", "tool_use_pre", "2026-08-18T10:00:01Z", toolData("bash", "tu_1", "pre", "ls")))
			if snap.Disposition != tc.want {
				t.Fatalf("Disposition for %s = %q, want %q — %s", tc.state, snap.Disposition, tc.want, tc.why)
			}
			if tc.want == DispositionRecent && !snap.Disposition.Terminal() {
				t.Fatal("Terminal() must agree with the classifier")
			}
		})
	}
}

func TestDisposition_FailureEventOnALiveRowNeedsYouButTerminalIdleDoesNot(t *testing.T) {
	failed := eventLine("eng_disp", "engagement_failed", "2026-08-18T10:00:10Z", nil)

	live := dispFixture(t, registry.StateInvoking, liveLease(), at(10, 0, 30), failed)
	if !live.Lifecycle.FailurePresent {
		t.Fatal("engagement_failed did not reach the lifecycle projection — the Family A fold is not wired")
	}
	if live.Disposition != DispositionNeedsYou {
		t.Fatalf("Disposition = %q for a failure on a still-live row, want %q", live.Disposition, DispositionNeedsYou)
	}

	recovered := dispFixture(t, registry.StateIdle, nil, at(10, 0, 30), failed)
	if !recovered.Lifecycle.FailurePresent {
		t.Fatal("fixture lost the failure event")
	}
	if recovered.Disposition != DispositionRecent {
		t.Fatalf("Disposition = %q for a failure that settled to idle, want %q — the registry owns the final state",
			recovered.Disposition, DispositionRecent)
	}
}

func TestDisposition_MissingLogDoesNotManufactureStaleness(t *testing.T) {
	snap := dispFixture(t, registry.StateInvoking, liveLease(), at(12, 0, 0), "")

	if snap.LeaseState != supervisor.StateInvoking {
		t.Fatalf("fixture produced LeaseState %q: the lease expired and the ladder is answering instead of the clause under test", snap.LeaseState)
	}

	if snap.Disposition != DispositionActive {
		t.Fatalf("Disposition = %q with no readable log, want %q — a missing log degrades the read, it is not evidence about the run",
			snap.Disposition, DispositionActive)
	}
}

func TestDisposition_RegistryHasTheRowButTheLogDoesNot(t *testing.T) {
	snap := dispFixture(t, registry.StateInvoking, liveLease(), at(10, 0, 30),
		eventLine("eng_other", "tool_use_pre", "2026-08-18T10:00:20Z", toolData("bash", "tu_1", "pre", "ls")))

	if snap.DecodedEventCount != 0 {
		t.Fatalf("fixture leaked events into eng_disp (count %d)", snap.DecodedEventCount)
	}
	if snap.Disposition != DispositionStale {
		t.Fatalf("Disposition = %q, want %q — a readable log with nothing for this row is an observation, not blindness",
			snap.Disposition, DispositionStale)
	}
}

func TestDisposition_MintingWithNoEventsIsNotStale(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_disp", registry.StateMinting)
	row.CreatedAt = "2026-08-18T10:00:00Z"
	writeRow(t, dir, row)
	logDir := writeEvents(t, dir,
		eventLine("eng_other", "tool_use_pre", "2026-08-18T10:00:20Z", toolData("bash", "tu_1", "pre", "ls")))

	report, err := Query(Options{
		RegistryRoot: dir, LogDir: logDir, IncludeTerminal: true,
		Now: at(10, 0, 30), Probe: func(int) bool { return true }, Host: "testhost",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	snap := report.Snapshots[0]
	if snap.LeaseState != supervisor.StateMinting {
		t.Fatalf("fixture produced LeaseState %q, want minting", snap.LeaseState)
	}
	if snap.Disposition != DispositionActive {
		t.Fatalf("Disposition = %q for a minting row with no events, want %q", snap.Disposition, DispositionActive)
	}
}

func TestDisposition_DriverReportedSilenceOutranksTheRecomputedClock(t *testing.T) {
	snap := dispFixture(t, registry.StateInvoking, liveLease(), at(10, 0, 30),
		eventLine("eng_disp", "telemetry_silent", "2026-08-18T10:00:25Z",
			map[string]interface{}{"observation": "no_decoded_events"}))

	if len(snap.Warnings) == 0 {
		t.Fatal("fixture did not produce a warning")
	}
	if snap.SecondsSinceLastEvent >= staleSilenceSeconds {
		t.Fatalf("fixture is not isolating the warning path: recomputed silence %ds already crosses the threshold", snap.SecondsSinceLastEvent)
	}
	if snap.Disposition != DispositionStale {
		t.Fatalf("Disposition = %q, want %q — the driver said it was quiet", snap.Disposition, DispositionStale)
	}
}

func TestLifecycle_FamilyAEventsReachTheReadModel(t *testing.T) {
	lines := strings.Join([]string{
		eventLine("eng_disp", "engagement_started", "2026-08-18T10:00:01Z", nil),
		eventLine("eng_disp", "workflow_launch_enriched", "2026-08-18T10:00:02Z", nil),
		eventLine("eng_disp", "lease_renewed", "2026-08-18T10:00:03Z", nil),
		eventLine("eng_disp", "lease_renewed", "2026-08-18T10:00:04Z", nil),
		eventLine("eng_disp", "lease_state_changed", "2026-08-18T10:00:05Z", nil),
		eventLine("eng_disp", "engagement_captured", "2026-08-18T10:00:06Z", nil),
		eventLine("eng_disp", "workflow_terminated", "2026-08-18T10:00:07Z", nil),
	}, "")

	snap := dispFixture(t, registry.StateInvoking, liveLease(), at(10, 0, 30), lines)

	if snap.DecodedEventCount != 7 {
		t.Fatalf("DecodedEventCount = %d, want 7", snap.DecodedEventCount)
	}
	lc := snap.Lifecycle
	checks := []struct {
		name string
		got  string
		want string
	}{
		{"StartedAt", lc.StartedAt, "2026-08-18T10:00:01Z"},
		{"WorkflowEnrichedAt", lc.WorkflowEnrichedAt, "2026-08-18T10:00:02Z"},
		{"LastLeaseStateAt", lc.LastLeaseStateAt, "2026-08-18T10:00:05Z"},
		{"CapturedAt", lc.CapturedAt, "2026-08-18T10:00:06Z"},
		{"WorkflowTerminatedAt", lc.WorkflowTerminatedAt, "2026-08-18T10:00:07Z"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("Lifecycle.%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	if lc.LeaseRenewals != 2 {
		t.Errorf("Lifecycle.LeaseRenewals = %d, want 2", lc.LeaseRenewals)
	}
	if !lc.WorkflowTerminated {
		t.Error("Lifecycle.WorkflowTerminated = false, want true")
	}
	if lc.FailurePresent {
		t.Error("Lifecycle.FailurePresent = true with no engagement_failed in the fixture")
	}
}

func TestLifecycle_StartIsFirstAndCaptureIsLast(t *testing.T) {
	lines := strings.Join([]string{
		eventLine("eng_disp", "engagement_started", "2026-08-18T10:00:01Z", nil),
		eventLine("eng_disp", "engagement_captured", "2026-08-18T10:00:02Z", nil),
		eventLine("eng_disp", "engagement_started", "2026-08-18T10:00:03Z", nil),
		eventLine("eng_disp", "engagement_captured", "2026-08-18T10:00:04Z", nil),
	}, "")

	snap := dispFixture(t, registry.StateInvoking, liveLease(), at(10, 0, 30), lines)

	if snap.Lifecycle.StartedAt != "2026-08-18T10:00:01Z" {
		t.Errorf("StartedAt = %q, want the FIRST start (10:00:01) — a resume must not overwrite the run's origin", snap.Lifecycle.StartedAt)
	}
	if snap.Lifecycle.CapturedAt != "2026-08-18T10:00:04Z" {
		t.Errorf("CapturedAt = %q, want the LAST capture (10:00:04) — the newest capture is the current result", snap.Lifecycle.CapturedAt)
	}
}

func TestLifecycle_CarriesNoLeaseStateString(t *testing.T) {
	snap := dispFixture(t, registry.StateInvoking, liveLease(), at(10, 0, 30),
		eventLine("eng_disp", "lease_state_changed", "2026-08-18T10:00:05Z",
			map[string]interface{}{"lease_state": "abandoned", "previous": "invoking"}))

	if snap.Lifecycle.LastLeaseStateAt != "2026-08-18T10:00:05Z" {
		t.Fatalf("LastLeaseStateAt = %q, want the event timestamp", snap.Lifecycle.LastLeaseStateAt)
	}
	if snap.LeaseState == supervisor.StateAbandoned {
		t.Fatal("a lease_state_changed payload overrode supervisor.Evaluate — the log must never outrank the ladder")
	}
	if snap.Disposition != DispositionActive {
		t.Fatalf("Disposition = %q, want %q — the event's claim must not reach the classifier", snap.Disposition, DispositionActive)
	}
}

func TestLifecycle_UnparseableTimestampIsCarriedAsUnadmitted(t *testing.T) {
	snap := dispFixture(t, registry.StateInvoking, liveLease(), at(10, 0, 30),
		eventLine("eng_disp", "engagement_started", "not-a-timestamp", nil))

	if snap.Lifecycle.StartedAt != Unadmitted {
		t.Fatalf("StartedAt = %q, want %q — a malformed timestamp must be admitted as the constant, not repaired or zeroed",
			snap.Lifecycle.StartedAt, Unadmitted)
	}
	if strings.Contains(snap.Lifecycle.StartedAt, "1970") {
		t.Fatal("an unparseable timestamp rendered as the epoch")
	}
}
