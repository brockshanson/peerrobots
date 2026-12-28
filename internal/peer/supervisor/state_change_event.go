package supervisor

import (
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

// EmitStateChange appends one lease_state_changed event through
// event.LeaseStateChanged (schemas/event.v2.json's
// lease_state_changed_data branch). Exported for a future collector (peer
// reap or equivalent — `peer status` reports only and never writes,
// including to the event log) that continuously re-evaluates leases and
// wants to record an observed transition.
//
// NOT CALLED from `peer status`'s implementation (status/query.go): status
// must be genuinely read-only — cmd/peer/status_cmd_test.go asserts
// byte-identical files under the event log root across a status
// invocation, and an event append would fail that assertion. The schema
// branch and this producer exist and are tested (state_change_event_test.go)
// so a future continuous evaluator has a conformant, tested place to call
// into; nothing calls it during a normal `peer status` run. This is a
// documented, deliberate scope boundary, not an oversight.
func EmitStateChange(w *pevent.Writer, engagementID string, state, previousState LeaseState, evaluatedAt time.Time, pid int, pidAlive bool) error {
	_, err := w.Append(engagementID, pevent.LeaseStateChanged, "peer", "supervisor", map[string]interface{}{
		"state":          string(state),
		"previous_state": string(previousState),
		"evaluated_at":   evaluatedAt.UTC().Format(time.RFC3339),
		"pid":            pid,
		"pid_alive":      pidAlive,
	})
	return err
}
