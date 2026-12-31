package status

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func TestWaitReadinessReadsRowAndLeaseWithoutOpeningEvents(t *testing.T) {
	root := t.TempDir()
	const id = "eng_wait_readiness"
	row := baseRow(id, registry.StateIdle)
	writeRow(t, root, row)

	const host = "wait-readiness-host"
	const expiresAt = "2026-12-22T12:00:00Z"
	writeLease(t, root, id, &supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       id,
		Pid:                4242,
		Host:               host,
		ClockSource:        "wall",
		RenewedAt:          "2026-12-22T11:55:00Z",
		LeaseExpiresAt:     expiresAt,
		LeaseTTLSeconds:    300,
	})

	logDir := filepath.Join(root, "events")
	if err := os.MkdirAll(filepath.Join(logDir, pevent.StreamFile), 0o755); err != nil {
		t.Fatalf("make unreadable event-stream fixture: %v", err)
	}

	snapshot, err := WaitReadiness(Options{
		RegistryRoot: root,
		LogDir:       logDir,
		EngagementID: id,
		Host:         host,
		Now:          func() time.Time { return time.Date(2026, 12, 22, 11, 56, 0, 0, time.UTC) },
		Probe:        func(pid int) bool { return pid == 4242 },
	})
	if err != nil {
		t.Fatalf("WaitReadiness: %v", err)
	}
	if snapshot.State != registry.StateIdle || snapshot.LeaseState != supervisor.StateIdle {
		t.Fatalf("state = (%s, %s), want idle row/evaluation", snapshot.State, snapshot.LeaseState)
	}
	if !snapshot.LeasePresent || snapshot.LeasePID != 4242 || snapshot.LeaseHost != host || snapshot.LeaseExpiresAt != expiresAt {
		t.Fatalf("lease readiness = %+v, want the sidecar facts", snapshot)
	}
}

func TestOnlyAMissingRecordCountsAsNoEngagement(t *testing.T) {
	root := t.TempDir()
	const broken = "eng_broken_record"
	if err := os.WriteFile(filepath.Join(root, broken+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for id, missing := range map[string]bool{broken: false, "eng_never_started": true} {
		opts := Options{RegistryRoot: root, EngagementID: id}
		_, waited := WaitReadiness(opts)
		_, asked := Query(opts)
		for from, err := range map[string]error{"wait": waited, "status": asked} {
			var none *ErrNotFound
			if err == nil || errors.As(err, &none) != missing {
				t.Errorf("%s %s: %v", from, id, err)
			}
		}
	}
}
