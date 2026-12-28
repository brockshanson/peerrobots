package supervisor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDumpLeaseForConformance(t *testing.T) {
	if os.Getenv("PEER_SUPERVISOR_CONFORMANCE_DUMP") != "1" {
		return
	}
	root := os.Getenv("PEER_SUPERVISOR_CONFORMANCE_DIR")
	if root == "" {
		t.Fatal("PEER_SUPERVISOR_CONFORMANCE_DIR must be set when PEER_SUPERVISOR_CONFORMANCE_DUMP=1")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", root, err)
	}

	fixedNow := time.Date(2026, 8, 12, 18, 0, 10, 0, time.UTC)
	stop, lease, err := Start(Options{
		EngagementID:  "eng_conformance_dump",
		DriverTier:    "cli",
		LeaseDir:      root,
		Pid:           74795,
		Host:          "conformance-host",
		TTL:           5 * time.Minute,
		RenewInterval: time.Hour,
		Now:           func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop.Stop()

	if lease == nil {
		t.Fatal("Start returned a nil lease")
	}

	// Copy the sidecar to a stable, discoverable name — the JS harness
	// reads exactly this file rather than globbing the lease dir, the same
	// findOne-by-pattern discipline the engage conformance dump uses.
	src, err := os.ReadFile(filepath.Join(root, "eng_conformance_dump.lease.json"))
	if err != nil {
		t.Fatalf("read produced lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "lease.json"), src, 0o644); err != nil {
		t.Fatalf("write stable-named copy: %v", err)
	}
}
