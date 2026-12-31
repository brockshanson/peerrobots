// promote.go implements the `promote` verb: converting a bounded
// engagement to resumable in place. It mints no new engagement_id —
// "reinstall keeps the UUID; replacement mints a new one" for engagements
// — and never touches the worktree, the bead, or the envelope history; it
// only flips the row's tenure and, optionally, attaches a bead if none
// exists yet.
package engage

import (
	"fmt"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// PromoteOptions configures one `peer promote <engagement_id>` call.
type PromoteOptions struct {
	RegistryRoot string
	// BeadID attaches a bead to the row if it has none. A promoted
	// engagement without a bead has no owner once this call returns
	// "resumable" — the caller should always supply one unless the row
	// already carries a bead_id.
	BeadID string
}

// ErrNotBounded is returned when the row's tenure is already resumable (or
// any other non-bounded value) — promote is a one-way, idempotent-refusing
// conversion, not a toggle.
var ErrNotBounded = fmt.Errorf("promote: engagement is not tenure=bounded")

// ErrNoContinuation is returned when the row has no continuation handle to
// resume — promoting an engagement nothing can re-enter would create a
// resumable row with no way to act on the resumability it claims.
var ErrNoContinuation = fmt.Errorf("the agent kept no session to resume")

// ErrScopeUnknown is returned when the row has a continuation handle but no
// recorded continuation.scope. Its engagement_schema_version predates the
// scope field, so the handle's re-entry capability was never measured; re-run
// a turn to backfill before promotion can be decided.
var ErrScopeUnknown = fmt.Errorf("an older peer started this and did not record whether its session can be resumed; run another turn, then promote")

// ErrScopeNotAnySession is returned when the row's continuation exists but
// its driver-asserted scope is not any_session: tenure follows the
// continuation's proven scope. Promoting an owning_session-scoped (or
// none-scoped) continuation to tenure resumable would write a
// schema-invalid row — engagement.v1's tenure conditional requires
// continuation.scope == any_session for tenure == resumable.
var ErrScopeNotAnySession = fmt.Errorf("this session can only be resumed by the process that started it")

// Promote converts tenure bounded -> resumable in place, under
// registry.Update's per-engagement lock: a concurrent in-flight ask/nudge
// holds its row across a provider call, and a Load-then-Save shape here
// could silently revert the tenure/bead_id this function just wrote if
// that concurrent write landed in between. Update reads the row fresh,
// inside the lock, immediately before writing, so there is no window in
// which a concurrent writer's change can be clobbered by this one — and
// none of promote's own preconditions are re-checked against a value
// older than the row Update just loaded.
//
// It refuses (rather than silently no-opping) when the row is not bounded
// or carries no resumable continuation, because both are cases where
// "resumable" would be a false claim about the row.
func Promote(engagementID string, opts PromoteOptions) (*registry.Row, error) {
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = registry.DefaultRoot
	}
	row, err := registry.Update(opts.RegistryRoot, engagementID, func(row *registry.Row) error {
		if row.State == registry.StateRetired {
			return fmt.Errorf("promote: engagement %s is retired, cannot promote", engagementID)
		}
		if row.Tenure != "bounded" {
			return ErrNotBounded
		}
		if !row.Continuation.Usable() {
			return ErrNoContinuation
		}
		if row.Continuation.Scope == "" {
			return ErrScopeUnknown
		}
		if row.Continuation.Scope != envelope.ScopeAnySession {
			return ErrScopeNotAnySession
		}

		row.Tenure = "resumable"
		if row.BeadID == nil && opts.BeadID != "" {
			beadID := opts.BeadID
			row.BeadID = &beadID
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}
