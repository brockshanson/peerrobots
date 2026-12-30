package supervisor

import (
	"os"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentWorkerStopped(t *testing.T) {
	const id = "eng_stopped"
	stamp := func(pid int) time.Time { return time.Unix(int64(pid), 0).UTC() }
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		for range 12 {
			p.Barrier()
			if err := RecordWorkerStopped(p.Dir, id, stamp(os.Getpid())); err != nil {
				t.Fatal(err)
			}
			got, err := LoadWorkerStopped(p.Dir, id)
			if err != nil || got == nil || got.Pid <= 0 || got.StoppedAt != stamp(got.Pid).Format(time.RFC3339) {
				t.Fatalf("partial stop fact: %+v, %v", got, err)
			}
		}
	}, nil)
}

func TestConcurrentLease(t *testing.T) {
	const id = "eng_lease"
	proctest.Run(t, 3, nil, func(p *proctest.Process) {
		for i := range 20 {
			now := time.Unix(int64(os.Getpid()+i), 0).UTC()
			l := Lease{LeaseSchemaVersion: LeaseSchemaVersion, EngagementID: id, Pid: os.Getpid(), RenewalCount: i, RenewedAt: now.Format(time.RFC3339), LeaseExpiresAt: now.Add(time.Minute).Format(time.RFC3339), LeaseTTLSeconds: 60}
			if err := writeLease(p.Dir, &l); err != nil {
				t.Fatal(err)
			}
			got, err := LoadLease(p.Dir, id)
			if err != nil || got == nil || got.EngagementID != id {
				t.Fatalf("bad lease: %+v, %v", got, err)
			}
			want := time.Unix(int64(got.Pid+got.RenewalCount), 0).UTC()
			if got.RenewedAt != want.Format(time.RFC3339) || got.LeaseExpiresAt != want.Add(time.Minute).Format(time.RFC3339) {
				t.Fatalf("mixed lease: %+v", got)
			}
		}
	}, func(dir string) {
		got, err := LoadLease(dir, id)
		if err != nil || got == nil || got.RenewalCount != 19 {
			t.Fatalf("last renewal: %+v, %v", got, err)
		}
		ReleaseLease(dir, id)
		if got, err := LoadLease(dir, id); err != nil || got != nil {
			t.Fatalf("lease still present: %+v, %v", got, err)
		}
	})
}

func TestConcurrentLeaseHandoff(t *testing.T) {
	for _, late := range []string{"stop", "renew", "callback"} {
		t.Run(late, func(t *testing.T) {
			const id = "eng_handoff"
			proctest.Run(t, 2, nil, func(p *proctest.Process) {
				start := func() *Handle {
					h, _, err := Start(Options{EngagementID: id, LeaseDir: p.Dir, RenewInterval: time.Hour})
					if err != nil {
						t.Fatal(err)
					}
					return h
				}
				var h *Handle
				if p.Index == 0 {
					h = start()
				}
				p.Barrier()
				if p.Index == 1 {
					h = start()
				}
				p.Barrier()
				if p.Index == 0 {
					switch late {
					case "stop":
						h.Stop()
					case "renew":
						_, _ = h.s.renew(2)
					case "callback":
						h.SetFirstOutputAt(time.Now())
					}
				}
				p.Barrier()
				if p.Index == 1 {
					lease, err := LoadLease(p.Dir, id)
					if err != nil || lease == nil || lease.Pid != os.Getpid() || lease.FirstOutputAt != "" {
						t.Fatalf("prior worker %s displaced the new lease for %d: %+v, %v", late, os.Getpid(), lease, err)
					}
				}
				p.Barrier()
				h.Stop()
			}, func(dir string) {
				if l, err := LoadLease(dir, id); l != nil || err != nil {
					t.Fatalf("new owner could not release lease: %+v, %v", l, err)
				}
			})
		})
	}
}

func TestSameProcessLeaseHandoff(t *testing.T) {
	dir := t.TempDir()
	const id = "eng_next"
	opts := Options{EngagementID: id, LeaseDir: dir, RenewInterval: time.Hour, Now: func() time.Time { return time.Unix(1234, 0) }}
	first, _, err := Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Stop()
	next, _, err := Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Stop()
	first.SetFirstOutputAt(time.Now())
	first.Stop()
	got, err := LoadLease(dir, id)
	if err != nil || got == nil || got.FirstOutputAt != "" {
		t.Fatalf("two turns with identical initial lease bytes: %+v, %v", got, err)
	}
	next.SetFirstOutputAt(time.Unix(4321, 0))
	got, err = LoadLease(dir, id)
	if err != nil || got == nil || got.FirstOutputAt == "" {
		t.Fatalf("successor update: %+v, %v", got, err)
	}
}

func TestConcurrentLeaseProgress(t *testing.T) {
	const id = "eng_progress"
	proctest.Run(t, 2, nil, func(p *proctest.Process) {
		if p.Index == 0 {
			h, _, err := Start(Options{EngagementID: id, LeaseDir: p.Dir, RenewInterval: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Stop()
			s := h.s
			s.mu.Lock()
			s.firstOutputAt = time.Now().UTC().Format(time.RFC3339Nano)
			callbackCount := s.renewalCount
			s.renewalCount++
			next := s.renewalCount
			s.mu.Unlock()
			if _, err := s.renew(next); err != nil {
				t.Fatal(err)
			}
			p.Barrier()
			p.Barrier()
			if _, err := s.writeSidecar(callbackCount); err != nil {
				t.Fatal(err)
			}
			p.Barrier()
			p.Barrier()
			return
		}
		for _, point := range []string{"after tick", "after delayed callback"} {
			p.Barrier()
			l, err := LoadLease(p.Dir, id)
			if err != nil || l == nil || l.RenewalCount != 2 || l.FirstOutputAt == "" {
				t.Fatalf("%s: want renewal 2 and first output, got %+v, %v", point, l, err)
			}
			p.Barrier()
		}
	}, nil)
}

func TestLeaseRemovedByOlderPeerComesBack(t *testing.T) {
	dir := t.TempDir()
	h, _, err := Start(Options{EngagementID: "eng_old", LeaseDir: dir, RenewInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(leasePath(dir, "eng_old")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.renew(2); err != nil {
		t.Fatal(err)
	}
	if l, err := LoadLease(dir, "eng_old"); err != nil || l == nil || l.RenewalCount != 2 {
		t.Fatalf("lease did not come back: %+v, %v", l, err)
	}
	h.Stop()
	if l, err := LoadLease(dir, "eng_old"); err != nil || l != nil {
		t.Fatalf("lease outlived its worker: %+v, %v", l, err)
	}
}
