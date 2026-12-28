package askbudget

import (
	"context"
	"reflect"
	"sort"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
)

type Slot = admissionrecord.Slot
type PlanGrant = admissionrecord.PlanGrant

const KindHire = admissionrecord.KindHire
const KindAskPlan = admissionrecord.KindAskPlan

type PlanRequest struct {
	RequestSHA256 string
	ID            string
	Kind          string
	Slots         []Slot
}

// RowAdmission is the validated canonical storage decoder projection. It is
// never decoded by a parallel envelope parser in this package.
type RowAdmission struct {
	Grant PlanGrant
	Role  string
}
type PlanDecision struct {
	Decision
	PlanID string `json:"plan_id,omitempty"`
	Slots  []Slot `json:"slots,omitempty"`
}
type PlanLookupRecord struct {
	Grant PlanGrant `json:"grant"`
}

func validatePlan(q PlanRequest) error {
	if (q.Kind != KindHire || q.RequestSHA256 != "" || admissionrecord.ValidateSlots(q.ID, q.Slots) != nil) && (q.Kind != KindAskPlan || admissionrecord.ValidateAskSlots(q.ID, q.Slots) != nil || !hashutil.ValidSHA256Hex(q.RequestSHA256)) {
		return fail("budget_config_invalid")
	}
	return nil
}
func EvaluatePlan(p Policy, now time.Time, q PlanRequest, e Evidence) (PlanDecision, error) {
	if err := validatePlan(q); err != nil {
		return PlanDecision{}, err
	}
	d, err := evaluatePool(p, now, q.ID, &q, e, func() error { return nil })
	return planDecision(d, q), err
}
func planDecision(d Decision, q PlanRequest) PlanDecision {
	out := PlanDecision{Decision: d}
	if d.Admitted {
		out.PlanID = q.ID
		out.Slots = append([]Slot(nil), q.Slots...)
	}
	return out
}
func grantFor(d Decision, q PlanRequest) PlanGrant {
	version := 1
	if q.Kind == KindAskPlan {
		version = 2
	}
	return PlanGrant{GrantVersion: version, RequestSHA256: q.RequestSHA256, PlanID: q.ID, Kind: q.Kind, AdmittedAt: d.EffectiveNow, Mode: d.Mode, Limit: d.Limit, WindowSeconds: d.WindowSeconds, CountBefore: d.CountBefore, CountAfter: d.CountAfter, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: len(q.Slots), Slots: append([]Slot(nil), q.Slots...)}
}
func (s Service) AdmitPlan(ctx context.Context, root string, q PlanRequest, p Policy) (PlanDecision, error) {
	if q.Kind != KindHire {
		return PlanDecision{}, fail("budget_config_invalid")
	}
	q.Slots = append([]Slot(nil), q.Slots...)
	if err := validatePlan(q); err != nil {
		return PlanDecision{}, err
	}
	d, e := s.admit(ctx, root, Request{}, &q, p)
	return planDecision(d, q), e
}

func evaluatePool(p Policy, now time.Time, id string, proposed *PlanRequest, e Evidence, check func() error) (Decision, error) {
	invalid := func() (Decision, error) { return Decision{}, fail("budget_evidence_invalid") }
	if err := p.validate(); err != nil {
		return Decision{}, err
	}
	now = now.UTC().Truncate(time.Second)
	if now.IsZero() {
		return Decision{}, fail("budget_config_invalid")
	}
	effective := now
	if e.HighWater != "" {
		high, err := parseStamp(e.HighWater)
		if err != nil {
			return Decision{}, err
		}
		if high.After(effective) {
			effective = high
		}
	}
	d := Decision{Mode: ModeEnforced, Enforced: !p.Off, Unit: "admitted_ask_attempt", CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, Limit: p.Limit, WindowSeconds: p.WindowSeconds, CheckedAt: stamp(now), EffectiveNow: stamp(effective), ClockClamped: effective.After(now)}
	units := 1
	if proposed != nil {
		units = len(proposed.Slots)
		d.Unit = admissionrecord.CountUnit
	}
	if proposed != nil {
		d.ChargedUnits = units
	}
	if p.Off {
		d.Mode = ModeOff
	}
	times := map[string]time.Time{}
	allIDs := map[string]bool{}
	rows := map[string]Row{}
	plans := map[string]PlanGrant{}
	originals := map[string]PlanGrant{}
	owners := map[string]string{}
	members := map[string]PlanGrant{}
	indices := map[string]int{}
	addOriginal := func(g PlanGrant) error {
		if admissionrecord.Validate(g) != nil {
			return fail("budget_evidence_invalid")
		}
		at, err := parseStamp(g.AdmittedAt)
		if err != nil || at.After(effective) {
			return fail("budget_evidence_invalid")
		}
		if old, ok := originals[g.PlanID]; ok && !reflect.DeepEqual(old, g) {
			return fail("budget_evidence_invalid")
		}
		ids := []string{g.PlanID}
		for _, slot := range g.Slots {
			ids = append(ids, slot.ID)
		}
		for _, x := range ids {
			if owner, ok := owners[x]; ok && owner != g.PlanID {
				return fail("budget_evidence_invalid")
			}
			owners[x] = g.PlanID
			allIDs[x] = true
		}
		originals[g.PlanID] = g
		return nil
	}
	for _, g := range e.Plans {
		if err := check(); err != nil {
			return Decision{}, err
		}
		if _, ok := plans[g.PlanID]; ok {
			return invalid()
		}
		if err := addOriginal(g); err != nil {
			return invalid()
		}
		plans[g.PlanID] = g
		for i, slot := range g.Slots {
			members[slot.ID] = g
			indices[slot.ID] = i
		}
	}
	for _, r := range e.Rows {
		if err := check(); err != nil {
			return Decision{}, err
		}
		if !validID(r.ID) {
			return invalid()
		}
		if _, ok := rows[r.ID]; ok {
			return invalid()
		}
		at, err := parseStamp(r.CreatedAt)
		if err != nil || at.After(effective) {
			return invalid()
		}
		switch r.Verb {
		case "ask", "hire", "harness", "council":
		default:
			return invalid()
		}
		rows[r.ID] = r
		allIDs[r.ID] = true
		if r.Verb == KindAsk {
			times[r.ID] = at
		}
	}
	maxLower := effective.Add(-time.Duration(MaxWindowSeconds) * time.Second)
	for rowID, binding := range e.Admissions {
		if err := check(); err != nil {
			return Decision{}, err
		}
		r, ok := rows[rowID]
		if !ok || (binding.Grant.Kind == KindHire && r.Verb != "hire") || (binding.Grant.Kind == KindAskPlan && r.Verb != "ask") {
			return invalid()
		}
		g := binding.Grant
		if err := addOriginal(g); err != nil {
			return invalid()
		}
		at, _ := parseStamp(g.AdmittedAt)
		rt, _ := parseStamp(r.CreatedAt)
		if rt.Before(at) {
			return invalid()
		}
		bound := binding.Role == "parent" && (len(g.Slots) > 1 || g.Kind == KindAskPlan) && rowID == g.PlanID
		for _, slot := range g.Slots {
			if slot.Role != "judge" && slot.Role == binding.Role && slot.ID == rowID {
				bound = true
			}
		}
		if bound && binding.Role == "parent" && g.Kind == KindAskPlan {
			delete(times, rowID)
		}
		if !bound {
			return invalid()
		}
		retained, exists := plans[g.PlanID]
		if exists && !reflect.DeepEqual(retained, g) {
			return invalid()
		}
		if (g.Kind == KindAskPlan || at.After(maxLower)) && !exists {
			return invalid()
		}
	}
	for rowID := range rows {
		if _, owned := owners[rowID]; owned {
			if _, ok := e.Admissions[rowID]; !ok {
				return invalid()
			}
		}
	}
	seen := map[string]bool{}
	for _, t := range e.Tickets {
		if err := check(); err != nil {
			return Decision{}, err
		}
		at, err := parseStamp(t.AdmittedAt)
		if err != nil || !validID(t.ID) || seen[t.ID] || t.Units != 1 || (t.Mode != ModeEnforced && t.Mode != ModeOff) || at.After(effective) || t.Limit < 1 || t.Limit > 100000 || t.WindowSeconds < 1 || t.WindowSeconds > MaxWindowSeconds || t.CountBefore < 0 || t.CountBefore > 200000 || t.CountAfter < 1 || t.CountAfter > 200016 || (t.Mode == ModeEnforced && t.CountAfter > t.Limit) || t.CountAfter != t.CountBefore+1 {
			return invalid()
		}
		seen[t.ID] = true
		switch t.Kind {
		case KindAsk:
			if t.PlanID != "" || t.Role != "" {
				return invalid()
			}
			if _, owned := owners[t.ID]; owned {
				return invalid()
			}
			if r, ok := rows[t.ID]; ok {
				rt, _ := parseStamp(r.CreatedAt)
				if r.Verb != KindAsk || rt.Before(at) {
					return invalid()
				}
			}
		case KindHire, KindAskPlan:
			g, ok := members[t.ID]
			i := indices[t.ID]
			if !ok || t.Kind != g.Kind || t.PlanID != g.PlanID || t.Role != g.Slots[i].Role || t.AdmittedAt != g.AdmittedAt || t.Mode != g.Mode || t.Limit != g.Limit || t.WindowSeconds != g.WindowSeconds || t.CountBefore != g.CountBefore+i || t.CountAfter != g.CountBefore+i+1 {
				return invalid()
			}
			if t.Role == "judge" {
				if _, ok := rows[t.ID]; ok {
					return invalid()
				}
			}
		default:
			return invalid()
		}
		allIDs[t.ID] = true
		times[t.ID] = at
	}
	for member := range members {
		if !seen[member] {
			return invalid()
		}
	}
	if allIDs[id] {
		return Decision{}, fail("budget_already_admitted")
	}
	if proposed != nil {
		for _, slot := range proposed.Slots {
			if allIDs[slot.ID] {
				return Decision{}, fail("budget_already_admitted")
			}
		}
	}
	lower := effective.Add(-time.Duration(p.WindowSeconds) * time.Second)
	expiries := []time.Time{}
	for _, at := range times {
		if err := check(); err != nil {
			return Decision{}, err
		}
		if at.After(lower) {
			d.CountBefore++
			expiries = append(expiries, at.Add(time.Duration(p.WindowSeconds)*time.Second))
		}
	}
	d.CountAfter = d.CountBefore
	if !p.Off && d.CountBefore+units > p.Limit {
		need := d.CountBefore + units - p.Limit
		if need <= len(expiries) {
			sort.Slice(expiries, func(i, j int) bool { return expiries[i].Before(expiries[j]) })
			d.RetryAt = stamp(expiries[need-1])
		}
		return d, fail("budget_exceeded")
	}
	d.Admitted = true
	d.ID = id
	d.ChargedUnits = units
	d.CountAfter += units
	return d, nil
}
