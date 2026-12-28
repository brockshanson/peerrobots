package supervisor

import (
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// LeaseState is the vocabulary `peer status` reports. It is a PURE,
// DERIVED value — never stored — computed fresh by Evaluate on every read.
type LeaseState string

const (
	// StateMinting/Idle/Error/Retired mirror registry.State verbatim: the
	// row wins over the lease whenever it is already terminal-ish or has
	// not yet reached invoking (ladder rungs 1-2).
	StateMinting LeaseState = "minting"
	StateIdle    LeaseState = "idle"
	StateError   LeaseState = "error"
	StateRetired LeaseState = "retired"

	// StateInvoking is the healthy positive signal: a fresh, unexpired
	// lease on an invoking row (ladder rung 4).
	StateInvoking LeaseState = "invoking"

	// StateUnknownLiveness covers a lease-less invoking row (pre-lease
	// window, or a tier-2 row the supervisor structurally refuses — ladder
	// rung 3) and a cross-host lease (ladder rung 7). Never "abandoned":
	// absence of a mechanism is not evidence of death.
	StateUnknownLiveness LeaseState = "unknown-liveness"

	// StateSuspect is a REPORT, never an authority. It covers the
	// post-sleep false positive: an expired lease with a pid that still
	// probes alive. No code path may act on this value alone.
	StateSuspect LeaseState = "suspect"

	// StateAbandoned is terminal-ish: expired lease AND a dead pid (ladder
	// rung 5). Only this state, never suspect, authorizes anything beyond
	// reporting — and even then, only through peer reap's own gates.
	StateAbandoned LeaseState = "abandoned"
)

// PidProbe reports whether pid appears to be a live process. DefaultPidProbe
// is the production implementation; tests inject a fake.
//
// No pid-reuse defence exists: a recorded pid can be reused by an
// unrelated process after a long sleep, and probe(pid) will report the
// stranger alive. This is TOLERATED, not overlooked: the evaluator is
// structured (see Evaluate below) so pid evidence can only ever move a
// verdict TOWARD caution — a false "alive" degrades abandoned to suspect,
// never the reverse. suspect authorizes nothing, so the false positive is
// safe by construction.
type PidProbe func(pid int) bool

// DefaultMintingNoLeaseAbandonmentAfter is the conservative age floor for a
// minting row that has no lease at all. Two hours is twenty-four production
// lease TTLs (DefaultLeaseTTL is five minutes): it leaves ample room for local
// worktree setup, scheduler delay, and a suspended machine before recovery
// even considers a process probe. Age never authorizes reaping on its own;
// EvaluateMintingWithoutLease also requires same-host, recorded-PID evidence
// that the minting process is dead.
const DefaultMintingNoLeaseAbandonmentAfter = 2 * time.Hour

// EvaluateMintingWithoutLease evaluates only the narrow crash window where a
// durable minting row exists but no first lease was ever written. Its state is
// minting unless every independent condition for abandonment holds. The
// returned reason is for an operator-facing recovery decision; callers must
// not recreate this ladder from individual Row fields.
func EvaluateMintingWithoutLease(row *registry.Row, now time.Time, probe PidProbe, currentHost string) (LeaseState, string) {
	if row == nil || row.MintPID == nil {
		return StateMinting, "legacy row has no mint_pid"
	}
	if row.MintHost == "" {
		return StateMinting, "mint_host is absent"
	}
	if row.MintHost != currentHost {
		return StateMinting, "mint_host differs from this host"
	}
	mintedAt, err := time.Parse(time.RFC3339, row.CreatedAt)
	if err != nil {
		return StateMinting, "mint created_at is unreadable"
	}
	age := now.Sub(mintedAt)
	if age <= DefaultMintingNoLeaseAbandonmentAfter {
		return StateMinting, "mint age is below the lease-less abandonment bound"
	}
	if probe == nil {
		return StateMinting, "mint_pid liveness probe is unavailable"
	}
	if probe(*row.MintPID) {
		return StateMinting, "mint_pid is alive"
	}
	return StateAbandoned, "mint_pid is dead on this host after the lease-less abandonment bound"
}

// Evaluate is the pure function the whole lease mechanism reduces to — a
// seven-rung precedence ladder:
//
//  1. row.State terminal (idle|error|retired) -> report it verbatim. The
//     row always wins over the lease: a stale sidecar after a clean exit
//     is harmless, not a correctness bug.
//  2. row.State == minting -> minting, except for the lease-less crash
//     window where a recorded local mint PID is dead after
//     DefaultMintingNoLeaseAbandonmentAfter. That narrow exception makes the
//     dead-before-first-lease case visible without treating age, a foreign
//     PID, or legacy rows as evidence of death.
//  3. row.State == invoking, no lease at all -> unknown-liveness. A
//     pre-lease row or a tier-2 row the supervisor structurally refuses.
//     Never abandoned: absence of a mechanism is not evidence of death.
//     4-7. row.State == invoking, lease present:
//     - lease.Host != currentHost -> unknown-liveness (comparability is
//     host identity, not server/local; checked BEFORE any time
//     comparison, because a cross-host lease's clock is not comparable
//     in the first place).
//     - malformed lease_expires_at -> treated as already-expired (a lease
//     record that cannot be understood is not evidence of liveness).
//     - now before expiry, probe(pid) alive (or no probe) -> invoking (the
//     healthy positive signal).
//     - now before expiry, probe(pid) dead -> suspect: the probe is
//     consulted even inside the lease window, but a dead pid under an
//     unexpired lease degrades only to suspect, never abandoned — the
//     TTL is what lets callers NOT have to trust the probe alone, e.g. a
//     just-forked child the prober cannot yet see.
//     - now at/after expiry, probe(pid) alive -> suspect: a report, never
//     an authority — a sleeping laptop keeps its pid alive so it can
//     never reach abandoned.
//     - now at/after expiry, probe(pid) dead, but lease.ProviderPid is
//     recorded AND probes alive -> suspect, not abandoned: "expired lease
//     + dead peer + alive child -> suspect". abandoned is the only state
//     that authorizes reaping, and reaping a row whose provider is still
//     burning quota is the exact harm this rung exists to prevent. Obeys
//     the same false-alive-degrades-only-toward-caution invariant as
//     every other probe use here (evaluator.go's PidProbe doc comment):
//     the child probe can only ever pull a verdict AWAY from abandoned,
//     never push it there, and it is consulted only in the one branch
//     that would otherwise BE abandoned — every other rung is unchanged.
//     - now at/after expiry, probe(pid) dead, and no child evidence (or
//     the child also probes dead) -> abandoned.
func Evaluate(row *registry.Row, lease *Lease, now time.Time, probe PidProbe, currentHost string) LeaseState {
	switch row.State {
	case registry.StateIdle:
		return StateIdle
	case registry.StateError:
		return StateError
	case registry.StateRetired:
		return StateRetired
	case registry.StateMinting:
		if lease == nil {
			state, _ := EvaluateMintingWithoutLease(row, now, probe, currentHost)
			return state
		}
		return StateMinting
	}

	if lease == nil {
		return StateUnknownLiveness
	}
	if lease.Host != currentHost {
		return StateUnknownLiveness
	}
	expiresAt, err := lease.ExpiresAt()
	if err != nil {
		// Malformed timestamp: cannot be understood, so it cannot attest
		// liveness. Fall through to the expired branch below.
		expiresAt = time.Time{}
	}
	if now.Before(expiresAt) {
		// an unexpired lease used to short-circuit here
		// unconditionally, so a supervisor reaped mid-run reported
		// "invoking" for the rest of the TTL — the probe exists and is
		// cheap, but sat unreachable behind this branch. Probe now, but
		// land on suspect, never abandoned: the TTL exists so callers do
		// not have to trust a probe alone (a just-forked child, or a pid
		// not yet visible to the prober, would otherwise be killed off by
		// a false negative). suspect is a report, never an authority
		// because it makes the disagreement between the lease
		// and the pid visible without letting probe evidence alone
		// authorize anything beyond expiry, same caution bias as D5.
		if probe != nil && !probe(lease.Pid) {
			return StateSuspect
		}
		return StateInvoking
	}
	if probe != nil && probe(lease.Pid) {
		return StateSuspect
	}
	if probe != nil && lease.ProviderPid != nil && probe(*lease.ProviderPid) {
		return StateSuspect
	}
	return StateAbandoned
}
