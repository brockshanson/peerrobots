package askbudget

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func requireAskbudgetSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func askPlan(id string, n int) AskPlanRequest {
	q := AskPlanRequest{ParentID: id, RequestSHA256: strings.Repeat("a", 64)}
	for i := 0; i < n; i++ {
		q.Children = append(q.Children, fmt.Sprintf("%s_child%d", id, i))
	}
	return q
}
func bindAskRows(t *testing.T, root string, g PlanGrant) {
	t.Helper()
	p := &registry.Row{EngagementID: g.PlanID, Verb: "ask", CreatedAt: g.AdmittedAt, ParentKind: "ask", AskPlanGrant: &g, AskPlanRole: "parent", FenceBasis: fence.BasisNoInvocation, State: registry.StateIdle}
	for _, s := range g.Slots {
		p.VoiceEngagementIDs = append(p.VoiceEngagementIDs, s.ID)
	}
	if e := registry.Create(root, p); e != nil {
		t.Fatal(e)
	}
	for _, s := range g.Slots {
		parent := g.PlanID
		c := &registry.Row{EngagementID: s.ID, Verb: "ask", CreatedAt: g.AdmittedAt, AskPlanGrant: &g, AskPlanRole: s.Role, ParentEngagementID: &parent, State: registry.StateIdle}
		if e := registry.Create(root, c); e != nil {
			t.Fatal(e)
		}
	}
}
func TestAskPlanAtomicZeroParentAndReplay(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	q := askPlan("eng_plan", 2)
	d, e := s.AdmitAskPlan(context.Background(), root, q, policy(3))
	if e != nil || !d.Admitted || d.Replay || d.ChargedUnits != 2 || d.CountAfter != 2 {
		t.Fatal("atomic reservation", d, e)
	}
	bindAskRows(t, root, d.Original)
	got, e := s.Admit(context.Background(), root, req("eng_single"), policy(3))
	if e != nil || got.CountBefore != 2 || got.CountAfter != 3 {
		t.Fatal("parent zero and children dedup", got, e)
	}
	before := stateBytes(t, root)
	replay, e := s.AdmitAskPlan(context.Background(), root, q, policy(1))
	if e != nil || !replay.Replay || replay.Admitted || !reflect.DeepEqual(replay.Original, d.Original) || !bytes.Equal(before, stateBytes(t, root)) {
		t.Fatal("exact replay must return custody without fresh charge or grant", replay, e)
	}
	for _, slot := range d.Original.Slots {
		g, e := s.VerifyAskPlanChild(context.Background(), root, slot.ID, q.RequestSHA256)
		if e != nil || !reflect.DeepEqual(*g, d.Original) {
			t.Fatal("child custody", g, e)
		}
	}
	if _, e = s.VerifyAskPlanChild(context.Background(), root, q.ParentID, q.RequestSHA256); Code(e) != "budget_plan_conflict" {
		t.Fatal("parent is not child", e)
	}
}
func TestAskPlanRefusalAndManifestConflicts(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	badHire := plan("eng_hire_bad", 2)
	badHire.RequestSHA256 = strings.Repeat("a", 64)
	_, badErr := s.AdmitPlan(context.Background(), root, badHire, policy(24))
	requireCode(t, badErr, "budget_config_invalid")
	q := askPlan("eng_over", 2)
	d, e := s.AdmitAskPlan(context.Background(), root, q, policy(1))
	requireCode(t, e, "budget_exceeded")
	if d.Admitted || d.CountBefore != 0 || d.CountAfter != 0 || d.ChargedUnits != 2 {
		t.Fatal("refusal must retain requested units without charge", d)
	}
	st, e := s.snapshot(context.Background(), root)
	if e != nil || len(st.Tickets) != 0 || len(st.Plans) != 0 {
		t.Fatal("refused partial reservation", st, e)
	}
	d, e = s.AdmitAskPlan(context.Background(), root, q, policy(2))
	if e != nil {
		t.Fatal(e)
	}
	before := stateBytes(t, root)
	for _, change := range []func(*AskPlanRequest){func(q *AskPlanRequest) { q.RequestSHA256 = strings.Repeat("b", 64) }, func(q *AskPlanRequest) { q.Children[0], q.Children[1] = q.Children[1], q.Children[0] }, func(q *AskPlanRequest) { q.ParentID = "eng_other" }} {
		bad := q
		bad.Children = append([]string(nil), q.Children...)
		change(&bad)
		_, e = s.AdmitAskPlan(context.Background(), root, bad, policy(24))
		requireCode(t, e, "budget_plan_conflict")
	}
	if !bytes.Equal(before, stateBytes(t, root)) {
		t.Fatal("conflict rewrote original custody")
	}
	for _, bad := range []AskPlanRequest{{ParentID: q.ParentID, Children: q.Children}, {ParentID: q.ParentID, Children: []string{q.ParentID}, RequestSHA256: q.RequestSHA256}, {ParentID: q.ParentID, Children: []string{"eng_x", "eng_x"}, RequestSHA256: q.RequestSHA256}} {
		_, e = s.AdmitAskPlan(context.Background(), root, bad, policy(24))
		requireCode(t, e, "budget_config_invalid")
	}
}
func TestAskPlanOrphanRetentionAndUncertainCommit(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	q := askPlan("eng_orphan", 2)
	d, e := s.AdmitAskPlan(context.Background(), root, q, policy(2))
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.Admit(context.Background(), root, req("eng_denied_orphan"), policy(2))
	requireCode(t, e, "budget_exceeded")
	s.Clock = func() time.Time { return time.Unix(100+MaxWindowSeconds+10, 0) }
	x, e := s.Admit(context.Background(), root, req("eng_after_window"), policy(2))
	if e != nil || x.CountBefore != 0 {
		t.Fatal("window expiry", x, e)
	}
	replay, e := s.AdmitAskPlan(context.Background(), root, q, policy(2))
	if e != nil || !replay.Replay || !reflect.DeepEqual(replay.Original, d.Original) {
		t.Fatal("orphan identity retained after capacity expiry", replay, e)
	}
	root = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	s = service(100)
	s.afterReplace = cancel
	d, e = s.AdmitAskPlan(ctx, root, q, policy(2))
	be, ok := e.(*Error)
	if !ok || !be.Uncertain || d.Admitted || d.Original.PlanID != "" {
		t.Fatal("uncertain commit must return no dispatch grant", d, e)
	}
	s.afterReplace = nil
	replay, e = s.AdmitAskPlan(context.Background(), root, q, policy(2))
	if e != nil || !replay.Replay || replay.Admitted {
		t.Fatal("uncertain retry is custody only", replay, e)
	}
}
func TestAskPlanCorruptParentAndMigration(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	_, e := s.Admit(context.Background(), root, req("eng_old"), policy(8))
	if e != nil {
		t.Fatal(e)
	}
	var old state
	if json.Unmarshal(stateBytes(t, root), &old) != nil || old.Version != 2 {
		t.Fatal("singleton source-stage compatibility", old)
	}
	q := askPlan("eng_new", 2)
	d, e := s.AdmitAskPlan(context.Background(), root, q, policy(8))
	if e != nil || d.CountBefore != 1 {
		t.Fatal("old/new pool", d, e)
	}
	var current state
	json.Unmarshal(stateBytes(t, root), &current)
	if current.Version != 3 || len(current.Tickets) != 3 {
		t.Fatal("v3 retains old tickets", current)
	}
	bindAskRows(t, root, d.Original)
	path := filepath.Join(root, q.ParentID+".json")
	raw, _ := os.ReadFile(path)
	for _, change := range []func(map[string]interface{}){func(m map[string]interface{}) { delete(m, "ask_plan_grant") }, func(m map[string]interface{}) { m["fence_basis"] = "ceiling" }, func(m map[string]interface{}) { m["ask_plan_role"] = "ask_0" }, func(m map[string]interface{}) { g := m["ask_plan_grant"].(map[string]interface{}); g["unknown"] = true }} {
		var m map[string]interface{}
		json.Unmarshal(raw, &m)
		change(m)
		bad, _ := json.Marshal(m)
		os.WriteFile(path, bad, 0600)
		_, e = s.Admit(context.Background(), root, req("eng_probe"), policy(8))
		requireCode(t, e, "budget_evidence_invalid")
	}
	os.WriteFile(path, raw, 0600)
	if _, e = s.VerifyAskPlanChild(context.Background(), root, q.Children[0], strings.Repeat("b", 64)); Code(e) != "budget_plan_conflict" {
		t.Fatal("digest mismatch", e)
	}
	current.Version = 2
	b, _ := json.Marshal(current)
	os.WriteFile(filepath.Join(root, stateName), b, 0600)
	_, e = s.Admit(context.Background(), root, req("eng_probe"), policy(8))
	requireCode(t, e, "budget_evidence_invalid")
}
func TestAskPlanProcessHelper(t *testing.T) {
	if os.Getenv("ASKPLAN_HELPER") != "1" {
		return
	}
	root := os.Getenv("ASKPLAN_ROOT")
	id := os.Getenv("ASKPLAN_ID")
	s := service(100)
	kind := os.Getenv("ASKPLAN_KIND")
	var units int
	var e error
	switch kind {
	case "ask":
		var d Decision
		d, e = s.Admit(context.Background(), root, req(id), policy(7))
		units = d.ChargedUnits
	case "hire":
		var d PlanDecision
		d, e = s.AdmitPlan(context.Background(), root, plan(id, 2), policy(7))
		units = d.ChargedUnits
	default:
		var d AskPlanAdmission
		d, e = s.AdmitAskPlan(context.Background(), root, askPlan(id, 2), policy(7))
		if !d.Replay {
			units = d.ChargedUnits
		}
	}
	if e != nil {
		fmt.Print("CODE:" + Code(e))
	} else {
		fmt.Printf("UNITS:%d", units)
	}
}
func TestAskPlanMixedProcessesAndConcurrentReplay(t *testing.T) {
	root := t.TempDir()
	alias := root + "_alias"
	requireAskbudgetSymlink(t, root, alias)
	defer os.Remove(alias)
	type result struct {
		out []byte
		e   error
	}
	rs := make([]result, 12)
	var wg sync.WaitGroup
	for i := range rs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := []string{"ask", "hire", "plan"}[i%3]
			r := root
			if i%2 == 0 {
				r = alias
			}
			c := exec.Command(os.Args[0], "-test.run=^TestAskPlanProcessHelper$")
			c.Env = append(os.Environ(), "ASKPLAN_HELPER=1", "ASKPLAN_ROOT="+r, "ASKPLAN_ID="+fmt.Sprintf("eng_process_%d", i), "ASKPLAN_KIND="+k)
			rs[i].out, rs[i].e = c.CombinedOutput()
		}(i)
	}
	wg.Wait()
	granted := 0
	for _, r := range rs {
		if r.e != nil {
			t.Fatal(string(r.out), r.e)
		}
		v := string(r.out)
		if strings.Contains(v, "UNITS:") {
			var n int
			fmt.Sscanf(v, "UNITS:%d", &n)
			granted += n
		} else if !strings.Contains(v, "CODE:budget_exceeded") {
			t.Fatal(v)
		}
	}
	st, e := service(100).snapshot(context.Background(), root)
	if e != nil || granted != len(st.Tickets) || granted > 7 || granted < 5 {
		t.Fatal("mixed shared pool conservation", granted, st, e)
	}
	root = t.TempDir()
	rs = make([]result, 8)
	for i := range rs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := exec.Command(os.Args[0], "-test.run=^TestAskPlanProcessHelper$")
			c.Env = append(os.Environ(), "ASKPLAN_HELPER=1", "ASKPLAN_ROOT="+root, "ASKPLAN_ID=eng_same", "ASKPLAN_KIND=plan")
			rs[i].out, rs[i].e = c.CombinedOutput()
		}(i)
	}
	wg.Wait()
	granted = 0
	for _, r := range rs {
		if r.e != nil {
			t.Fatal(r.e, string(r.out))
		}
		var n int
		if _, e := fmt.Sscanf(string(r.out), "UNITS:%d", &n); e != nil {
			t.Fatal(string(r.out))
		}
		granted += n
	}
	st, e = service(100).snapshot(context.Background(), root)
	if e != nil || granted != 2 || len(st.Tickets) != 2 || len(st.Plans) != 1 {
		t.Fatal("concurrent exact replay charges once", granted, st, e)
	}
}

func TestAskPlanBoundedIdentityStoreAndImmutableRows(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	bounds := defaultLimits
	bounds.tickets = 4
	s.bounds = &bounds
	q := askPlan("eng_retained", 2)
	d, e := s.AdmitAskPlan(context.Background(), root, q, policy(24))
	if e != nil {
		t.Fatal(e)
	}
	before := stateBytes(t, root)
	_, e = s.AdmitAskPlan(context.Background(), root, askPlan("eng_exhausted", 2), policy(24))
	requireCode(t, e, "budget_store_full")
	if !bytes.Equal(before, stateBytes(t, root)) {
		t.Fatal("retention exhaustion erased identity")
	}
	bindAskRows(t, root, d.Original)
	if _, e := registry.Update(root, q.Children[0], func(r *registry.Row) error { r.AskPlanGrant.RequestSHA256 = strings.Repeat("b", 64); return nil }); e != registry.ErrStorageImmutable {
		t.Fatal("mutable original grant", e)
	}
	row, e := registry.Load(root, q.Children[0])
	if e != nil {
		t.Fatal(e)
	}
	row.AskPlanGrant = nil
	row.AskPlanRole = ""
	if e = registry.Save(root, row); e != registry.ErrStorageImmutable {
		t.Fatal("downgraded custody", e)
	}
	for _, mut := range []func(*registry.Row){func(r *registry.Row) { r.Seat = "changed" }, func(r *registry.Row) { r.ModelRequested = "changed" }, func(r *registry.Row) { r.Brief.Path = "changed" }, func(r *registry.Row) { *r.ParentEngagementID = "eng_changed" }} {
		if _, e := registry.Update(root, q.Children[0], func(r *registry.Row) error { mut(r); return nil }); e != registry.ErrStorageImmutable {
			t.Fatal("execution manifest changed", e)
		}
	}
	st := state{Version: 3, HighWater: stamp(time.Unix(100+MaxWindowSeconds+10, 0)), Tickets: []Ticket{}, Plans: []PlanGrant{}}
	b, _ := json.Marshal(st)
	os.WriteFile(filepath.Join(root, stateName), b, 0600)
	s.Clock = func() time.Time { return time.Unix(100+MaxWindowSeconds+10, 0) }
	_, e = s.Admit(context.Background(), root, req("eng_broken_retention"), policy(24))
	requireCode(t, e, "budget_evidence_invalid")
}

func TestAskPlanRejectsMalformedRequestDigests(t *testing.T) {
	for _, digest := range []string{
		strings.Repeat("a", 63), strings.Repeat("a", 65), strings.Repeat("A", 64),
		strings.Repeat("g", 64), strings.Repeat("a", 63) + "\n",
	} {
		root := t.TempDir()
		s := service(100)
		request := askPlan("eng_digest", 2)
		request.RequestSHA256 = digest
		_, err := s.AdmitAskPlan(context.Background(), root, request, policy(2))
		requireCode(t, err, "budget_config_invalid")
		_, err = s.VerifyAskPlanChild(context.Background(), root, request.Children[0], digest)
		requireCode(t, err, "budget_config_invalid")
	}
}
