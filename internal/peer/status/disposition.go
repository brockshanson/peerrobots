package status

import (
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

// Disposition is the canonical engagement read model's answer to "which
// pile does this row belong in" — the one classification `peer status` and
// `peer-tui` share so the two interfaces cannot drift into separate
// vocabularies. The TUI cockpit groups its shell around exactly these
// values; nothing downstream re-derives them from LeaseState or
// registry.State, because two derivations of the same question is the
// drift this type exists to close.
//
// It is a PROJECTION, not a verdict. Every value below is a statement
// about what the reducer observed, the same discipline that keeps
// Recommendation usually-empty: NeedsYou means "a human has to look",
// never "this run is lost".
type Disposition string

const (
	// DispositionNeedsYou is the attention pile: liveness could not be
	// established for a row that is not terminal, or the row is terminal
	// BECAUSE it failed. Both are cases where no further observation will
	// resolve the question — only an operator decision will.
	DispositionNeedsYou Disposition = "needs-you"

	// DispositionActive is work in flight: a non-terminal row whose lease
	// is healthy and whose event stream is still moving.
	DispositionActive Disposition = "active"

	// DispositionStale is the honest middle. The row is non-terminal and
	// the lease has not failed the ladder, but the decode-silence clock
	// has run past the driver's own stall timeout, or the driver itself
	// reported silence, or the registry has the row and the log has
	// nothing. Something may be wedged; the reducer will not claim it is.
	// Kept distinct from NeedsYou deliberately: promoting every quiet run
	// to the attention pile is how an attention pile stops being read.
	DispositionStale Disposition = "stale"

	// DispositionRecent is a terminal row that ended without erroring —
	// the "here is what just finished" pile.
	DispositionRecent Disposition = "recent"
)

const staleSilenceSeconds = provstream.DefaultStallTimeoutSeconds

// logMissing is passed rather than inferred because "the log is gone" and
// "the log is present and says nothing about this engagement" are different
// observations, and only the second one is evidence about the run. A read
// against a missing log must not manufacture staleness for every row.
func deriveDisposition(s *Snapshot, logMissing bool) Disposition {
	switch s.LeaseState {
	case supervisor.StateAbandoned, supervisor.StateSuspect:
		return DispositionNeedsYou
	}

	//    Ordering against clause 1 is not a race: supervisor.Evaluate maps
	//    every terminal registry state straight to its own LeaseState and
	//    can never return Abandoned or Suspect for one (evaluator.go
	//    :86-95), and `peer ack` refuses a non-terminal row — so no
	//    harvested snapshot ever reaches clause 1 in the first place.
	if s.State.Terminal() {
		if s.State == registry.StateError && !s.Harvested {
			return DispositionNeedsYou
		}
		if s.Judge != nil && s.Judge.Open {
			return DispositionNeedsYou
		}
		return DispositionRecent
	}

	if s.Lifecycle.FailurePresent {
		return DispositionNeedsYou
	}

	if logMissing {
		return DispositionActive
	}

	if len(s.Warnings) > 0 {
		return DispositionStale
	}

	// 6. The registry has the row and the log has nothing for it. Minting
	//    is excluded: a row in the pre-lease window legitimately has no
	//    events yet, and calling that stale would flag every engagement
	//    for its first seconds. This mirrors deriveRecommendation's
	//    identical carve-out rather than inventing a second rule.
	if s.DecodedEventCount == 0 && s.LeaseState != supervisor.StateMinting {
		return DispositionStale
	}

	if s.SecondsSinceLastEventKnown && s.SecondsSinceLastEvent >= staleSilenceSeconds {
		return DispositionStale
	}

	return DispositionActive
}

// NeedsAttention is the cockpit's one-question helper. It exists so a
// consumer never writes `d == DispositionNeedsYou || d == ...` and quietly
// acquires a different definition of the attention pile than the one the
// classifier holds.
func (d Disposition) NeedsAttention() bool { return d == DispositionNeedsYou }

// Terminal reports whether this disposition describes a run that has
// stopped. Stale is NOT terminal — that is the entire point of the value:
// a wedged run is still running as far as anything here can observe.
func (d Disposition) Terminal() bool { return d == DispositionRecent }
