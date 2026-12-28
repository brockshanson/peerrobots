package askbudget

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func plan(id string, n int) PlanRequest {
	slots := []Slot{}
	for i := 0; i < n; i++ {
		slots = append(slots, Slot{ID: fmt.Sprintf("%s_voice%d", id, i), Role: fmt.Sprintf("voice_%d", i)})
	}
	if n == 1 {
		slots[0].ID = id
	} else {
		slots = append(slots, Slot{ID: id + "_judge", Role: "judge"})
	}
	return PlanRequest{ID: id, Kind: KindHire, Slots: slots}
}
func planEvidence(t *testing.T, id string, n int, second int64) Evidence {
	t.Helper()
	q := plan(id, n)
	d, e := EvaluatePlan(policy(24), at(second), q, Evidence{})
	if e != nil {
		t.Fatal(e)
	}
	g := grantFor(d.Decision, q)
	tickets := []Ticket{}
	for i, slot := range q.Slots {
		tickets = append(tickets, Ticket{ID: slot.ID, AdmittedAt: g.AdmittedAt, Kind: KindHire, Units: 1, Mode: g.Mode, Limit: g.Limit, WindowSeconds: g.WindowSeconds, CountBefore: i, CountAfter: i + 1, PlanID: g.PlanID, Role: slot.Role})
	}
	return Evidence{HighWater: g.AdmittedAt, Plans: []PlanGrant{g}, Tickets: tickets, Admissions: map[string]RowAdmission{}}
}
func TestPlanUnitsBatchRefusalAndRetry(t *testing.T) {
	for n, want := range map[int]int{1: 1, 2: 3, 3: 4, 4: 5} {
		d, e := EvaluatePlan(policy(24), at(100), plan("eng_plan", n), Evidence{})
		if e != nil || d.ChargedUnits != want || d.CountAfter != want {
			t.Fatalf("planned units %d: %+v %v", n, d, e)
		}
	}
	ev := Evidence{Tickets: []Ticket{ticket("eng_a", 100), ticket("eng_b", 200)}}
	d, e := EvaluatePlan(policy(3), at(300), plan("eng_plan", 2), ev)
	requireCode(t, e, "budget_exceeded")
	if d.Admitted || d.PlanID != "" || len(d.Slots) != 0 || d.CountAfter != 2 || d.RetryAt != stamp(at(3800)) {
		t.Fatal("batch denial or sufficient-expiry incorrect", d)
	}
	d, e = EvaluatePlan(policy(2), at(300), plan("eng_plan", 2), ev)
	requireCode(t, e, "budget_exceeded")
	if d.RetryAt != "" {
		t.Fatal("impossible batch retry_at", d)
	}
}
func TestPlanUnionProvenanceAndExpiry(t *testing.T) {
	ev := planEvidence(t, "eng_parent", 2, 100)
	g := ev.Plans[0]
	ev.Rows = []Row{{g.PlanID, "hire", stamp(at(100))}, {g.Slots[0].ID, "hire", stamp(at(100))}, {"eng_cli", "hire", stamp(at(100))}}
	ev.Admissions[g.PlanID] = RowAdmission{g, "parent"}
	ev.Admissions[g.Slots[0].ID] = RowAdmission{g, "voice_0"}
	d, e := Evaluate(policy(24), at(200), req("eng_ask"), ev)
	if e != nil || d.CountBefore != 3 {
		t.Fatal("parent/voice union and orphan judge count", d, e)
	}
	expired := ev
	expired.Plans = nil
	expired.Tickets = nil
	d, e = Evaluate(policy(24), at(100+MaxWindowSeconds), req("eng_ask"), expired)
	if e != nil || d.CountBefore != 0 {
		t.Fatal("expired original custody must not poison future asks", d, e)
	}
	_, e = Evaluate(policy(24), at(200), req("eng_ask"), expired)
	requireCode(t, e, "budget_evidence_invalid")
	_, e = Evaluate(policy(24), at(100+MaxWindowSeconds), req(g.Slots[2].ID), expired)
	requireCode(t, e, "budget_already_admitted")
	conflict := expired
	conflict.Admissions = map[string]RowAdmission{}
	for k, v := range expired.Admissions {
		conflict.Admissions[k] = v
	}
	bad := g
	bad.Limit = 25
	conflict.Admissions[g.Slots[0].ID] = RowAdmission{bad, "voice_0"}
	_, e = Evaluate(policy(24), at(100+MaxWindowSeconds), req("eng_ask"), conflict)
	requireCode(t, e, "budget_evidence_invalid")
	missing := ev
	missing.Tickets = ev.Tickets[:2]
	_, e = Evaluate(policy(24), at(200), req("eng_ask"), missing)
	requireCode(t, e, "budget_evidence_invalid")
	missing = ev
	missing.Admissions = nil
	_, e = Evaluate(policy(24), at(200), req("eng_ask"), missing)
	requireCode(t, e, "budget_evidence_invalid")
}
func TestPlanCollisionsOffAndInvalidShapes(t *testing.T) {
	ev := planEvidence(t, "eng_old", 2, 100)
	p := policy(1)
	p.Off = true
	d, e := EvaluatePlan(p, at(200), plan("eng_next", 4), ev)
	if e != nil || d.Enforced || d.Mode != "off" || d.CountBefore != 3 || d.CountAfter != 8 {
		t.Fatal(d, e)
	}
	for _, id := range []string{"eng_old", ev.Plans[0].Slots[0].ID, ev.Plans[0].Slots[2].ID} {
		_, e = EvaluatePlan(p, at(200), plan(id, 1), ev)
		requireCode(t, e, "budget_already_admitted")
	}
	q := plan("eng_old", 2)
	q.Slots = plan("eng_fresh", 2).Slots
	_, e = EvaluatePlan(p, at(200), q, ev)
	requireCode(t, e, "budget_already_admitted")
	q = plan("eng_new", 2)
	q.Slots[1].ID = ev.Plans[0].Slots[0].ID
	_, e = EvaluatePlan(p, at(200), q, ev)
	requireCode(t, e, "budget_already_admitted")
	q = plan("eng_single", 1)
	q.ID = "eng_other"
	_, e = EvaluatePlan(p, at(200), q, ev)
	requireCode(t, e, "budget_config_invalid")
	q = plan("eng_new", 2)
	q.Slots = q.Slots[:2]
	_, e = EvaluatePlan(p, at(200), q, ev)
	requireCode(t, e, "budget_config_invalid")
}
func TestPlanStoreMigrationLookupAndRetention(t *testing.T) {
	root := t.TempDir()
	oldTicket := ticket("eng_ask_old", 100)
	old := state{Version: 1, HighWater: stamp(at(100)), Tickets: []Ticket{oldTicket}}
	b, _ := json.Marshal(map[string]interface{}{"version": old.Version, "high_water": old.HighWater, "tickets": old.Tickets})
	os.WriteFile(filepath.Join(root, stateName), b, 0600)
	q := plan("eng_plan", 2)
	d, e := service(200).AdmitPlan(context.Background(), root, q, policy(4))
	if e != nil || d.CountBefore != 1 || d.CountAfter != 4 {
		t.Fatal(d, e)
	}
	var st state
	if json.Unmarshal(stateBytes(t, root), &st) != nil || st.Version != 2 || !reflect.DeepEqual(st.Tickets[0], oldTicket) || len(st.Plans) != 1 || len(st.Tickets) != 4 {
		t.Fatal("v1 charges not preserved", st)
	}
	original := string(stateBytes(t, root))
	lookup, e := service(200).LookupPlan(context.Background(), root, q.ID)
	if e != nil || lookup == nil || lookup.Grant.ChargedUnits != 3 {
		t.Fatal(lookup, e)
	}
	if original != string(stateBytes(t, root)) {
		t.Fatal("lookup wrote")
	}
	_, e = service(300).AdmitPlan(context.Background(), root, q, policy(24))
	requireCode(t, e, "budget_already_admitted")
	if original != string(stateBytes(t, root)) {
		t.Fatal("duplicate plan refreshed")
	}
	_, e = service(300).Admit(context.Background(), root, req("eng_later"), policy(4))
	requireCode(t, e, "budget_exceeded")
	p := policy(24)
	p.WindowSeconds = 1
	admit(t, service(301), root, "eng_short", p)
	_, e = service(302).Admit(context.Background(), root, req("eng_wide"), policy(4))
	requireCode(t, e, "budget_exceeded")
	admit(t, service(200+MaxWindowSeconds), root, "eng_prune", policy(24))
	lookup, e = service(200+MaxWindowSeconds).LookupPlan(context.Background(), root, q.ID)
	if e != nil || lookup != nil {
		t.Fatal("plan did not prune with tickets", lookup, e)
	}
}
func TestPlanStoreAtomicDenialUncertaintyAndUnknownRows(t *testing.T) {
	root := t.TempDir()
	admit(t, service(100), root, "eng_ask", policy(3))
	d, e := service(200).AdmitPlan(context.Background(), root, plan("eng_plan", 2), policy(3))
	requireCode(t, e, "budget_exceeded")
	if d.Admitted {
		t.Fatal("partial batch granted")
	}
	var st state
	json.Unmarshal(stateBytes(t, root), &st)
	if len(st.Tickets) != 1 || len(st.Plans) != 0 || st.HighWater != stamp(at(200)) {
		t.Fatal("batch denial altered tickets", st)
	}
	s := service(300)
	ctx, cancel := context.WithCancel(context.Background())
	s = service(300)
	s.afterReplace = cancel
	_, e = s.AdmitPlan(ctx, root, plan("eng_uncertain", 2), policy(24))
	if er, ok := e.(*Error); !ok || !er.Uncertain {
		t.Fatal("uncertain commit missing", e)
	}
	lookup, e := service(300).LookupPlan(context.Background(), root, "eng_uncertain")
	if e != nil || lookup == nil || lookup.Grant.ChargedUnits != 3 {
		t.Fatal("possible batch charge lost", lookup, e)
	}
	root = t.TempDir()
	os.WriteFile(filepath.Join(root, "eng_mcp.json"), []byte(`{"engagement_schema_version":{"encoding":"peer.mcp-admitted-row.v1"},"row":{}}`), 0600)
	_, e = service(300).AdmitPlan(context.Background(), root, plan("eng_plan", 1), policy(24))
	requireCode(t, e, "budget_evidence_invalid")
}
func TestPlanStrictStateRejectsAmbiguity(t *testing.T) {
	root := t.TempDir()
	_, e := service(100).AdmitPlan(context.Background(), root, plan("eng_plan", 2), policy(24))
	if e != nil {
		t.Fatal(e)
	}
	original := string(stateBytes(t, root))
	for _, mut := range []string{strings.Replace(original, `"version":2`, `"version":2,"version":2`, 1), strings.Replace(original, `"plan_id":`, `"PLAN_ID":`, 1), strings.Replace(original, `"count_before":0,`, "", 1), strings.Replace(original, `"high_water":`, `"HIGH_WATER":`, 1)} {
		os.WriteFile(filepath.Join(root, stateName), []byte(mut), 0600)
		_, e = service(200).Admit(context.Background(), root, req("eng_ask"), policy(24))
		requireCode(t, e, "budget_evidence_invalid")
	}
}
