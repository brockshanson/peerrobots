package supervisor

import (
	"sync"
	"testing"
	"time"
)

func TestSetProviderPidAfterStopDoesNotRecreateLease(t *testing.T) {
	dir := t.TempDir()
	h, _, err := Start(Options{EngagementID: "eng_a", LeaseDir: dir, Host: "h", ProviderPidProbe: func(int) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	h.Stop()
	h.SetProviderPid(4242)
	if l, _ := LoadLease(dir, "eng_a"); l != nil {
		t.Fatalf("lease re-created after Stop (provider_pid=%v)", l.ProviderPid)
	}
}

func TestConcurrentSidecarWritesNeverPublishATornLease(t *testing.T) {
	dir := t.TempDir()
	h, _, err := Start(Options{EngagementID: "eng_b", LeaseDir: dir, Host: "h", RenewInterval: 50 * time.Microsecond, ProviderPidProbe: func(int) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Stop()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	var bad int
	var firstErr error
	var mu sync.Mutex
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			h.SetProviderPid(i)
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := LoadLease(dir, "eng_b"); err != nil {
				mu.Lock()
				bad++
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}
	}()
	time.Sleep(500 * time.Millisecond)
	close(stop)
	wg.Wait()
	if bad > 0 {
		t.Fatalf("torn lease reads=%d (first error: %v)", bad, firstErr)
	}
}
