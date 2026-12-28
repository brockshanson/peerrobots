package supervisor

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestDefaultsArePinned(t *testing.T) {
	if DefaultLeaseTTL != 5*time.Minute {
		t.Fatalf("DefaultLeaseTTL = %v, want 5m", DefaultLeaseTTL)
	}
	if DefaultRenewInterval != time.Minute {
		t.Fatalf("DefaultRenewInterval = %v, want 1m", DefaultRenewInterval)
	}
	if DefaultLeaseTTL < 3*DefaultRenewInterval {
		t.Fatalf("DefaultLeaseTTL (%v) must tolerate at least 3 missed renewals at DefaultRenewInterval (%v)", DefaultLeaseTTL, DefaultRenewInterval)
	}
}

func TestStartWritesFirstLeaseSynchronously(t *testing.T) {
	dir := t.TempDir()
	stop, first, err := Start(Options{
		EngagementID:  "eng_sync",
		DriverTier:    "cli",
		LeaseDir:      dir,
		TTL:           time.Hour,
		RenewInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop.Stop()

	if first == nil || first.RenewalCount != 1 {
		t.Fatalf("Start did not return the synchronous first lease: %+v", first)
	}
	onDisk, err := LoadLease(dir, "eng_sync")
	if err != nil {
		t.Fatalf("LoadLease: %v", err)
	}
	if onDisk == nil {
		t.Fatal("Start returned before the lease file existed on disk")
	}
	if onDisk.RenewalCount != 1 {
		t.Fatalf("on-disk renewal_count = %d, want 1", onDisk.RenewalCount)
	}
}

func TestSupervisorTicksAndStops(t *testing.T) {
	dir := t.TempDir()
	stop, _, err := Start(Options{
		EngagementID:  "eng_tick",
		DriverTier:    "cli",
		LeaseDir:      dir,
		TTL:           200 * time.Millisecond,
		RenewInterval: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	var last *Lease
	for time.Now().Before(deadline) {
		l, err := LoadLease(dir, "eng_tick")
		if err != nil {
			t.Fatalf("LoadLease: %v", err)
		}
		if l != nil && l.RenewalCount >= 3 {
			last = l
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if last == nil {
		t.Fatal("renewal_count never reached 3 within the bounded wait — ticker did not fire (M4: renewal made a no-op)")
	}

	stop.Stop()

	countAtStop := last.RenewalCount
	time.Sleep(300 * time.Millisecond)
	afterStop, err := LoadLease(dir, "eng_tick")
	if err != nil {
		t.Fatalf("LoadLease after stop: %v", err)
	}
	if afterStop != nil {
		t.Fatalf("lease file still present %v after stop() — release-on-exit did not run, or the goroutine is still renewing (renewal_count=%d, was %d at stop)",
			afterStop, afterStop.RenewalCount, countAtStop)
	}
}

func TestStartRefusesSessionTier(t *testing.T) {
	dir := t.TempDir()
	stop, lease, err := Start(Options{
		EngagementID: "eng_tier2",
		DriverTier:   "session",
		LeaseDir:     dir,
	})
	if err == nil {
		if stop != nil {
			stop.Stop()
		}
		t.Fatal("Start did not refuse driver_tier=session")
	}
	if stop != nil || lease != nil {
		t.Fatalf("Start returned a live stop/lease alongside an error: stop!=nil=%v lease=%v", stop != nil, lease)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "eng_tier2.lease.json")); !os.IsNotExist(statErr) {
		t.Fatalf("session-tier refusal still created a lease file: stat err=%v", statErr)
	}

	stop2, lease2, err2 := Start(Options{
		EngagementID: "eng_tier1",
		DriverTier:   "cli",
		LeaseDir:     dir,
	})
	if err2 != nil {
		t.Fatalf("Start refused driver_tier=cli: %v", err2)
	}
	defer stop2.Stop()
	if lease2 == nil {
		t.Fatal("Start with driver_tier=cli produced no lease")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "eng_tier1.lease.json")); statErr != nil {
		t.Fatalf("driver_tier=cli did not create a lease file: %v", statErr)
	}
}

func TestNoConcurrentWriterRegression(t *testing.T) {
	dir := t.TempDir()
	stop, _, err := Start(Options{
		EngagementID:  "eng_concurrent",
		DriverTier:    "cli",
		LeaseDir:      dir,
		TTL:           50 * time.Millisecond,
		RenewInterval: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = LoadLease(dir, "eng_concurrent")
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()
	stop.Stop()

	if _, statErr := os.Stat(filepath.Join(dir, "eng_concurrent.lease.json")); !os.IsNotExist(statErr) {
		t.Fatalf("lease file survived stop(): %v", statErr)
	}
}

func TestRenewalEmitsThroughLaneAConsts(t *testing.T) {
	logDir := t.TempDir()
	w, err := pevent.NewWriter(logDir, "sess", "run")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}

	leaseDir := t.TempDir()
	stop, _, err := Start(Options{
		EngagementID:  "eng_events",
		DriverTier:    "cli",
		LeaseDir:      leaseDir,
		TTL:           20 * time.Millisecond,
		RenewInterval: 5 * time.Millisecond,
		Events:        w,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if l, _ := LoadLease(leaseDir, "eng_events"); l != nil && l.RenewalCount >= 8 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	stop.Stop()

	data, err := os.ReadFile(filepath.Join(logDir, pevent.StreamFile))
	if err != nil {
		t.Fatalf("read event log: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("no lease_renewed events were emitted")
	}
	events := decodeJSONL(t, data)
	if len(events) == 0 {
		t.Fatal("decoded zero events")
	}
	for _, ev := range events {
		if ev["event_type"] != string(pevent.LeaseRenewed) {
			t.Fatalf("unexpected event_type %v (must emit through pevent.LeaseRenewed only)", ev["event_type"])
		}
	}
	seenCounts := map[int]bool{}
	for _, ev := range events {
		data, ok := ev["data"].(map[string]interface{})
		if !ok {
			t.Fatalf("event missing data object: %+v", ev)
		}
		rc, ok := data["renewal_count"].(float64)
		if !ok {
			t.Fatalf("event data missing renewal_count: %+v", data)
		}
		n := int(rc)
		if !PowerOfTwoBackoff(n) {
			t.Fatalf("emitted an event for renewal_count=%d, which PowerOfTwoBackoff says should NOT emit", n)
		}
		seenCounts[n] = true
	}
	if !seenCounts[1] {
		t.Fatal("first renewal (count=1) did not emit — the first renewal must always emit")
	}
}

func TestSetProviderPid_DoesNotDuplicateLeaseRenewedEvent(t *testing.T) {
	logDir := t.TempDir()
	w, err := pevent.NewWriter(logDir, "sess", "run")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	leaseDir := t.TempDir()
	handle, _, err := Start(Options{
		EngagementID:  "eng_pid_no_dup",
		DriverTier:    "cli",
		LeaseDir:      leaseDir,
		TTL:           time.Hour,
		RenewInterval: time.Hour,
		Events:        w,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer handle.Stop()

	handle.SetProviderPid(42424)

	data, err := os.ReadFile(filepath.Join(logDir, pevent.StreamFile))
	if err != nil {
		t.Fatalf("read event log: %v", err)
	}
	events := decodeJSONL(t, data)
	renewalOneCount := 0
	for _, ev := range events {
		if ev["event_type"] != string(pevent.LeaseRenewed) {
			continue
		}
		data, _ := ev["data"].(map[string]interface{})
		if rc, _ := data["renewal_count"].(float64); int(rc) == 1 {
			renewalOneCount++
		}
	}
	if renewalOneCount != 1 {
		t.Fatalf("got %d lease_renewed events at renewal_count=1 after SetProviderPid, want exactly 1 (the synchronous first renewal's own — SetProviderPid's out-of-cycle rewrite must be sidecar-only)", renewalOneCount)
	}

	lease, err := LoadLease(leaseDir, "eng_pid_no_dup")
	if err != nil || lease == nil || lease.ProviderPid == nil || *lease.ProviderPid != 42424 {
		t.Fatalf("lease = %+v, err=%v — SetProviderPid did not durably record the pid", lease, err)
	}
}
