package supervisor

import (
	"os"
	"testing"
	"time"
)

func TestFirstOutputFactsAreDurableAndSticky(t *testing.T) {
	dir := t.TempDir()
	times := []time.Time{
		time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 8, 10, 0, 1, 0, time.UTC),
	}
	now := func() time.Time { return times[0] }
	handle, _, err := Start(Options{
		EngagementID:     "eng_first_output",
		DriverTier:       "process",
		LeaseDir:         dir,
		TTL:              time.Hour,
		RenewInterval:    time.Hour,
		Now:              now,
		ProviderPidProbe: func(int) bool { return true },
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer handle.Stop()

	handle.SetProviderPid(os.Getpid())
	handle.SetFirstOutputAt(times[0])
	handle.SetFirstOutputAt(times[1])

	lease, err := LoadLease(dir, "eng_first_output")
	if err != nil {
		t.Fatalf("LoadLease: %v", err)
	}
	if lease.ProviderStartedAt != times[0].Format(time.RFC3339Nano) {
		t.Fatalf("provider_started_at=%q", lease.ProviderStartedAt)
	}
	if lease.FirstOutputAt != times[0].Format(time.RFC3339Nano) {
		t.Fatalf("first_output_at=%q, want the first observation to remain sticky", lease.FirstOutputAt)
	}
	if lease.LeaseSchemaVersion != "1.2.0" {
		t.Fatalf("lease schema version=%q, want 1.2.0", lease.LeaseSchemaVersion)
	}
}
