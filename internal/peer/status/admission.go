package status

import "github.com/peerrobots/peerrobots/internal/peer/registry"

// Admission is the stable, public identity of an ask-plan row's original
// admission. It is deliberately a projection, not the stored PlanGrant:
// request fingerprints, timestamps, capacity evidence, and slots do not help
// a status/result reader identify this row and must not leak through a broad
// serialization of the immutable record.
//
// MemberIndex is nil for the plan parent because it occupies no provider
// member slot. A child index is zero-based, matching PlanGrant.Slots.
type Admission struct {
	PlanID       string
	Role         string
	MemberIndex  *int
	ChargedUnits int
	GrantVersion int
}

// Registry decoding already rejects an ask-plan role that does not match the
// row's immutable grant. Keep the second check here anyway: an output helper
// must fail closed if it is ever handed an unvalidated Row directly.
func admissionOf(row *registry.Row) *Admission {
	if row == nil || row.AskPlanGrant == nil {
		return nil
	}
	g := row.AskPlanGrant
	out := &Admission{
		PlanID:       g.PlanID,
		ChargedUnits: g.ChargedUnits,
		GrantVersion: g.GrantVersion,
	}
	if row.AskPlanRole == "parent" && row.EngagementID == g.PlanID {
		out.Role = "parent"
		return out
	}
	for i, slot := range g.Slots {
		if slot.ID == row.EngagementID && slot.Role == row.AskPlanRole {
			out.Role = "child"
			out.MemberIndex = &i
			return out
		}
	}
	return nil
}
