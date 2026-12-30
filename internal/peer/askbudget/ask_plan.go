package askbudget

import (
	"context"
	"strconv"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
)

// AskPlanRequest binds the caller's canonical frozen execution manifest. IDs and
// digest must be retained across uncertainty; replay is custody, not launch authority.
type AskPlanRequest struct {
	ParentID      string
	Children      []string
	RequestSHA256 string
}
type AskPlanAdmission struct {
	Decision
	Original PlanGrant `json:"original"`
	Replay   bool      `json:"replay"`
}

func (s Service) AdmitAskPlan(ctx context.Context, root string, q AskPlanRequest, p Policy) (AskPlanAdmission, error) {
	slots := make([]Slot, len(q.Children))
	for i, id := range q.Children {
		slots[i] = Slot{ID: id, Role: "ask_" + strconv.Itoa(i)}
	}
	plan := PlanRequest{ID: q.ParentID, Kind: KindAskPlan, Slots: slots, RequestSHA256: q.RequestSHA256}
	if e := validatePlan(plan); e != nil {
		return AskPlanAdmission{}, e
	}
	d, e := s.admit(ctx, root, Request{}, &plan, p)
	out := AskPlanAdmission{Decision: d, Replay: d.replay}
	if d.original != nil {
		out.Original = *d.original
	}
	return out, e
}

// VerifyAskPlanChild validates retained reservation and canonical row binding.
// This grants no execution ownership: ResumeAsk must still win its durable CAS.
func (s Service) VerifyAskPlanChild(ctx context.Context, root, id, digest string) (*PlanGrant, error) {
	if !validID(id) || !hashutil.ValidSHA256Hex(digest) {
		return nil, fail("budget_config_invalid")
	}
	ctx, cancel := s.context(ctx)
	defer cancel()
	r, _, e := openRoot(root, false)
	if e != nil {
		return nil, safeError(e)
	}
	defer r.Close()
	lock, e := acquire(ctx, r, 2*time.Second)
	if e != nil {
		return nil, e
	}
	defer lock.Close()
	defer unlock(lock)
	b := scanBudget{bounds: s.getLimits(), afterReadChunk: s.afterReadChunk}
	st, e := loadState(ctx, r, &b)
	if e != nil {
		return nil, e
	}
	rows, bindings, e := loadRows(ctx, r, &b)
	if e != nil {
		return nil, e
	}
	if e = validateSnapshot(ctx, s, st, rows, bindings); e != nil {
		return nil, e
	}
	bound, ok := bindings[id]
	if !ok || bound.Grant.Kind != KindAskPlan || bound.Role == "parent" || bound.Grant.RequestSHA256 != digest {
		return nil, fail("budget_plan_conflict")
	}
	g := bound.Grant
	return &g, nil
}
func validateSnapshot(ctx context.Context, s Service, st state, rows []Row, bindings map[string]RowAdmission) error {
	ids := map[string]bool{}
	for _, r := range rows {
		ids[r.ID] = true
	}
	for _, t := range st.Tickets {
		ids[t.ID] = true
	}
	for _, g := range st.Plans {
		ids[g.PlanID] = true
	}
	probe := "eng_replay_probe"
	for ids[probe] {
		probe += "_x"
	}
	_, e := evaluatePool(Policy{Limit: DefaultLimit, WindowSeconds: DefaultWindowSeconds, Off: true}, s.now(), probe, nil, Evidence{HighWater: st.HighWater, Rows: rows, Tickets: st.Tickets, Plans: st.Plans, Admissions: bindings}, func() error { return check(ctx) })
	return e
}
