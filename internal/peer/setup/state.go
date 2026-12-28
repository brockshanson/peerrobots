// Package setup implements peer-setup, the sibling lifecycle companion
// that owns capability discovery → plan → apply → verify → receipts.
//
// It is a SEPARATE binary from peer (cmd/peer-setup, not a `peer setup`
// verb) because the peer runtime must not accumulate lifecycle verbs, and
// because the separate-binary shape (rustup/cargo, proto/moon, volta/node)
// is the strongest precedent for exactly this split.
//
// Two mechanisms are borrowed deliberately rather than reinvented:
//
//   - Terraform's FROZEN PLAN ARTIFACT: plan writes an artifact, apply
//     executes exactly that artifact and never recomputes. See plan.go.
//   - mise's LOCKFILE-SHAPED RECEIPT: checksum plus provenance per entry,
//     recording how a capability was verified, not merely that it was.
//
// This file holds the state vocabulary both halves share.
package setup

// State is the capability/component condition taxonomy receipts must
// distinguish. Collapsing any two of these is the
// defect it exists to prevent: "the host CLI is not installed" and "the
// host CLI is installed but refused us" call for completely different
// operator actions, and a boolean cannot tell them apart.
type State string

const (
	// StatePresent — found, current, and (where a functional probe ran)
	// working. This is the only state that means "nothing to do."
	StatePresent State = "present"

	// StateAbsent — genuinely not installed. Nothing was found at any
	// location this tool knows to look.
	StateAbsent State = "absent"

	// StateUnavailable — the component exists but could not be exercised
	// here: a binary that will not execute, a directory that cannot be
	// read, a host whose config location this platform does not define.
	// Distinct from absent because the fix is environmental, not an
	// install.
	StateUnavailable State = "unavailable"

	// StateUnauthorized — the component works and declined for credential
	// reasons. Peer never owns provider authentication (the arrival
	// spec's configuration rules), so this is always someone else's
	// login to perform, and must never be reported as a peer failure.
	//
	// Only a functional probe can produce this state. Detection alone
	// (detect.go) never does; verify (a later slice) does.
	StateUnauthorized State = "unauthorized"

	// StateStale — found and working, but at a version that disagrees
	// with what this tool expects. A version skew going unnoticed is
	// exactly what this state exists to prevent; naming it is what makes
	// the skew reportable rather than silently tolerated.
	StateStale State = "stale"

	// StateUnhealthy — found, current, and failing its own check. The
	// component is the problem, not its absence, version, or credentials.
	//
	// Like StateUnauthorized, only a functional probe produces this.
	StateUnhealthy State = "unhealthy"

	// StateUnknown — nobody looked, or the look was inconclusive. It is a
	// deliberate member of this set rather than an empty string, for the
	// same reason Layout.HookEvents distinguishes an absent key from an
	// empty value: "we did not determine this" must not be silently
	// readable as "false" or "fine."
	StateUnknown State = "unknown"
)

// Valid reports whether s is one of the defined states. A state that
// arrives from a plan artifact written by another version is checked
// rather than trusted.
func (s State) Valid() bool {
	switch s {
	case StatePresent, StateAbsent, StateUnavailable, StateUnauthorized,
		StateStale, StateUnhealthy, StateUnknown:
		return true
	}
	return false
}

// ProbeOnly reports whether s can only be produced by a functional probe
// (verify), never by passive detection. detect.go asserts this so a future
// change that has detection returning StateUnauthorized — the presence
// check masquerading as a functional one that OpenClaw's real-call
// capability scan exists to avoid — fails a test rather than a rehearsal.
func (s State) ProbeOnly() bool {
	return s == StateUnauthorized || s == StateUnhealthy
}
