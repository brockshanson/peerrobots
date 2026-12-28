package status

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func abandonedRowFixture(t *testing.T, dir string) {
	t.Helper()
	row := baseRow("eng_abandoned", registry.StateInvoking)
	row.CreatedAt = "2026-08-22T05:36:09Z"
	writeRow(t, dir, row)
	writeLease(t, dir, "eng_abandoned", &supervisor.Lease{
		Pid:            999999,
		Host:           "testhost",
		RenewedAt:      "2026-08-22T06:15:09Z",
		LeaseExpiresAt: "2026-08-22T06:20:09Z",
		RenewalCount:   40,
	})
}

func TestNextCheckAfter_AbandonedLeaseContributesNoShortCadence(t *testing.T) {
	dir := t.TempDir()
	abandonedRowFixture(t, dir)

	report, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       filepath.Join(dir, "no-events-here"),
		Now:          func() time.Time { return time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC) },
		Probe:        func(int) bool { return false },
		Host:         "testhost",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 || report.Snapshots[0].LeaseState != supervisor.StateAbandoned {
		t.Fatalf("fixture did not produce lease_state=abandoned: %+v", report.Snapshots)
	}
	if report.Freshness.NextCheckAfterSeconds == idlePollSeconds {
		t.Fatalf("next_check_after_seconds = %d (the idle cadence); an abandoned lease must not contribute a short cadence",
			report.Freshness.NextCheckAfterSeconds)
	}
}

func TestNextCheckAfter_LiveLeaseCadenceUnchanged(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_live", registry.StateInvoking)
	row.CreatedAt = "2026-08-22T05:36:09Z"
	writeRow(t, dir, row)
	writeLease(t, dir, "eng_live", &supervisor.Lease{
		Pid:            12345,
		Host:           "testhost",
		RenewedAt:      "2026-08-24T00:00:00Z",
		LeaseExpiresAt: "2026-08-24T01:00:00Z",
		RenewalCount:   1,
	})

	report, err := Query(Options{
		RegistryRoot: dir,
		LogDir:       filepath.Join(dir, "no-events-here"),
		Now:          func() time.Time { return time.Date(2026, 8, 24, 0, 0, 30, 0, time.UTC) },
		Probe:        func(int) bool { return true },
		Host:         "testhost",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 || report.Snapshots[0].LeaseState != supervisor.StateInvoking {
		t.Fatalf("fixture did not produce lease_state=invoking: %+v", report.Snapshots)
	}
	if report.Freshness.NextCheckAfterSeconds != idlePollSeconds {
		t.Fatalf("next_check_after_seconds = %d, want the unchanged idle cadence (%d) for a genuinely live lease",
			report.Freshness.NextCheckAfterSeconds, idlePollSeconds)
	}
}
