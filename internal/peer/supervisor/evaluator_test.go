package supervisor

import (
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func alwaysAlive(int) bool { return true }
func alwaysDead(int) bool  { return false }

func TestEvaluateLadder(t *testing.T) {
	base := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	const host = "host-a"
	const otherHost = "host-b"

	freshLease := &Lease{
		EngagementID:    "eng_1",
		Pid:             111,
		Host:            host,
		RenewedAt:       base.Format(time.RFC3339),
		LeaseExpiresAt:  base.Add(5 * time.Minute).Format(time.RFC3339),
		LeaseTTLSeconds: 300,
		RenewalCount:    3,
	}
	expiredLease := &Lease{
		EngagementID:    "eng_1",
		Pid:             111,
		Host:            host,
		RenewedAt:       base.Format(time.RFC3339),
		LeaseExpiresAt:  base.Add(-1 * time.Minute).Format(time.RFC3339),
		LeaseTTLSeconds: 300,
		RenewalCount:    3,
	}
	crossHostLease := &Lease{
		EngagementID:    "eng_1",
		Pid:             111,
		Host:            otherHost,
		RenewedAt:       base.Format(time.RFC3339),
		LeaseExpiresAt:  base.Add(5 * time.Minute).Format(time.RFC3339),
		LeaseTTLSeconds: 300,
		RenewalCount:    3,
	}
	malformedLease := &Lease{
		EngagementID:   "eng_1",
		Pid:            111,
		Host:           host,
		LeaseExpiresAt: "not-a-timestamp",
	}

	providerPid := 222
	expiredLeaseWithChild := &Lease{
		EngagementID:    "eng_1",
		Pid:             111,
		Host:            host,
		RenewedAt:       base.Format(time.RFC3339),
		LeaseExpiresAt:  base.Add(-1 * time.Minute).Format(time.RFC3339),
		LeaseTTLSeconds: 300,
		RenewalCount:    3,
		ProviderPid:     &providerPid,
	}
	freshLeaseWithChild := &Lease{
		EngagementID:    "eng_1",
		Pid:             111,
		Host:            host,
		RenewedAt:       base.Format(time.RFC3339),
		LeaseExpiresAt:  base.Add(5 * time.Minute).Format(time.RFC3339),
		LeaseTTLSeconds: 300,
		RenewalCount:    3,
		ProviderPid:     &providerPid,
	}
	crossHostLeaseWithChild := &Lease{
		EngagementID:    "eng_1",
		Pid:             111,
		Host:            otherHost,
		RenewedAt:       base.Format(time.RFC3339),
		LeaseExpiresAt:  base.Add(-1 * time.Minute).Format(time.RFC3339),
		LeaseTTLSeconds: 300,
		RenewalCount:    3,
		ProviderPid:     &providerPid,
	}
	peerDeadChildAlive := func(pid int) bool { return pid == providerPid }
	peerDeadChildDead := func(pid int) bool { return false }

	now := base.Add(1 * time.Minute)

	tests := []struct {
		name  string
		row   *registry.Row
		lease *Lease
		now   time.Time
		probe PidProbe
		want  LeaseState
	}{
		{"idle row, no lease", &registry.Row{State: registry.StateIdle}, nil, now, alwaysAlive, StateIdle},
		{"idle row, STALE UNRELEASED lease still on disk (release is best-effort)", &registry.Row{State: registry.StateIdle}, expiredLease, now, alwaysDead, StateIdle},
		{"error row", &registry.Row{State: registry.StateError}, nil, now, alwaysAlive, StateError},
		{"retired row", &registry.Row{State: registry.StateRetired}, nil, now, alwaysAlive, StateRetired},

		{"minting row, no lease", &registry.Row{State: registry.StateMinting}, nil, now, alwaysDead, StateMinting},

		{"invoking row, no lease (pre-lease or tier-2)", &registry.Row{State: registry.StateInvoking}, nil, now, alwaysDead, StateUnknownLiveness},

		{"invoking, fresh lease -> invoking (A3 G1)", &registry.Row{State: registry.StateInvoking}, freshLease, now, alwaysAlive, StateInvoking},
		{"invoking, fresh lease, dead-probe -> suspect", &registry.Row{State: registry.StateInvoking}, freshLease, now, alwaysDead, StateSuspect},
		{"invoking, fresh lease, nil probe -> invoking (no probe configured, cannot degrade)", &registry.Row{State: registry.StateInvoking}, freshLease, now, nil, StateInvoking},

		{"invoking, expired lease, pid dead -> abandoned (A1 G1)", &registry.Row{State: registry.StateInvoking}, expiredLease, now, alwaysDead, StateAbandoned},
		{"invoking, expired lease, pid ALIVE -> suspect, not abandoned (A1/A3 G2)", &registry.Row{State: registry.StateInvoking}, expiredLease, now, alwaysAlive, StateSuspect},

		{"invoking, cross-host lease (fresh) -> unknown-liveness", &registry.Row{State: registry.StateInvoking}, crossHostLease, now, alwaysAlive, StateUnknownLiveness},
		{"invoking, cross-host lease (expired) -> unknown-liveness, never abandoned", &registry.Row{State: registry.StateInvoking}, crossHostLease, base.Add(10 * time.Minute), alwaysDead, StateUnknownLiveness},

		{"invoking, malformed expiry, pid dead -> abandoned", &registry.Row{State: registry.StateInvoking}, malformedLease, now, alwaysDead, StateAbandoned},
		{"invoking, malformed expiry, pid alive -> suspect", &registry.Row{State: registry.StateInvoking}, malformedLease, now, alwaysAlive, StateSuspect},

		{"orphan case: expired lease, peer pid dead, child pid ALIVE -> suspect, not abandoned (C3-sample0068/D3(b))", &registry.Row{State: registry.StateInvoking}, expiredLeaseWithChild, now, peerDeadChildAlive, StateSuspect},
		{"expired lease, peer pid dead, child pid recorded but ALSO dead -> abandoned (unchanged)", &registry.Row{State: registry.StateInvoking}, expiredLeaseWithChild, now, peerDeadChildDead, StateAbandoned},
		{"caution bias: fresh lease, peer pid dead-probe, child pid recorded+alive -> STILL suspect, never invoking", &registry.Row{State: registry.StateInvoking}, freshLeaseWithChild, now, peerDeadChildAlive, StateSuspect},
		{"caution bias: expired lease, peer pid ALIVE, child pid recorded+alive -> STILL suspect (unchanged), never invoking", &registry.Row{State: registry.StateInvoking}, expiredLeaseWithChild, now, func(pid int) bool { return true }, StateSuspect},
		{"cross-host lease with a recorded child pid -> unknown-liveness (host gate wins first)", &registry.Row{State: registry.StateInvoking}, crossHostLeaseWithChild, now, peerDeadChildAlive, StateUnknownLiveness},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(tt.row, tt.lease, tt.now, tt.probe, host)
			if got != tt.want {
				t.Fatalf("Evaluate() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEvaluateNilProbeIsNotAlive(t *testing.T) {
	base := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	lease := &Lease{
		Pid: 1, Host: "h",
		LeaseExpiresAt: base.Add(-time.Minute).Format(time.RFC3339),
	}
	got := Evaluate(&registry.Row{State: registry.StateInvoking}, lease, base, nil, "h")
	if got != StateAbandoned {
		t.Fatalf("Evaluate() with nil probe = %q, want abandoned", got)
	}
}

func TestEvaluateMintingWithoutLeaseNeedsIndependentDeathEvidence(t *testing.T) {
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	const host = "mint-host"
	pid := 424242
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	atBound := now.Add(-2 * time.Hour).Format(time.RFC3339)
	young := now.Add(-time.Hour).Format(time.RFC3339)

	for _, tc := range []struct {
		name      string
		row       *registry.Row
		pidAlive  bool
		want      LeaseState
		wantProbe bool
	}{
		{"old dead local mint", &registry.Row{State: registry.StateMinting, CreatedAt: old, MintPID: &pid, MintHost: host}, false, StateAbandoned, true},
		{"old alive local mint", &registry.Row{State: registry.StateMinting, CreatedAt: old, MintPID: &pid, MintHost: host}, true, StateMinting, true},
		{"old dead foreign mint", &registry.Row{State: registry.StateMinting, CreatedAt: old, MintPID: &pid, MintHost: "other-host"}, false, StateMinting, false},
		{"mint exactly at bound is not older", &registry.Row{State: registry.StateMinting, CreatedAt: atBound, MintPID: &pid, MintHost: host}, false, StateMinting, false},
		{"young dead local mint", &registry.Row{State: registry.StateMinting, CreatedAt: young, MintPID: &pid, MintHost: host}, false, StateMinting, false},
		{"legacy mint without pid", &registry.Row{State: registry.StateMinting, CreatedAt: old, MintHost: host}, false, StateMinting, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probed := false
			got := Evaluate(tc.row, nil, now, func(int) bool {
				probed = true
				return tc.pidAlive
			}, host)
			if got != tc.want {
				t.Fatalf("Evaluate() = %q, want %q", got, tc.want)
			}
			if probed != tc.wantProbe {
				t.Fatalf("pid probe called = %v, want %v", probed, tc.wantProbe)
			}
		})
	}
}
