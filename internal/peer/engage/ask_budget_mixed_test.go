package engage

import (
	"context"
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResultAskBudgetUnreadableRecordKeepsResultShape(t *testing.T) {
	badRoot := filepath.Join(t.TempDir(), "not-a-registry")
	if err := os.WriteFile(badRoot, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := ResultAskBudget(context.Background(), badRoot, "eng_unreadable", "ask", 1, nil)
	if !got.Include || got.Budget == nil || got.Budget.Source != "uncertain" || !got.Budget.Uncertain || ValidateAskBudget(got.Budget) != nil || got.Warning != AskBudgetRecordUnavailableWarning {
		t.Fatalf("result custody = %+v, want explicit uncertain budget and warning", got)
	}
	if other := ResultAskBudget(context.Background(), badRoot, "eng_hire", "hire", 1, nil); other.Include || other.Budget != nil || other.Warning != "" {
		t.Fatalf("hire result custody = %+v, want no ask budget projection", other)
	}
}

func TestResultAskBudgetKeepsLiveFallbackAndExplainsMissingTicket(t *testing.T) {
	fallback := &AskBudget{Source: "uncertain", Uncertain: true, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope}
	root := t.TempDir()
	if got := ResultAskBudget(context.Background(), root, "eng_missing", "ask", 1, fallback); !got.Include || got.Budget != fallback || got.Warning != "" {
		t.Fatalf("synchronous custody = %+v, want its live fallback", got)
	}
	if got := ResultAskBudget(context.Background(), root, "eng_missing", "ask", 1, nil); !got.Include || got.Budget == nil || got.Budget.Source != "uncertain" || !got.Budget.Uncertain || ValidateAskBudget(got.Budget) != nil || got.Warning != AskBudgetRecordUnavailableWarning {
		t.Fatalf("missing ticket custody = %+v, want explicit uncertain budget plus warning", got)
	}
}

func TestAskHistoricalCustodySourceFieldsAndHireIsolation(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 10, 17, 7, 0, 0, 0, time.UTC)
	svc := askbudget.Service{Clock: func() time.Time { return now }}
	q := askbudget.PlanRequest{ID: "eng_hire", Kind: askbudget.KindHire, Slots: []askbudget.Slot{{ID: "eng_hire", Role: "voice_0"}}}
	if _, e := svc.AdmitPlan(context.Background(), root, q, askbudget.Policy{Limit: 24, WindowSeconds: 3600}); e != nil {
		t.Fatal(e)
	}
	if ticket, e := svc.Lookup(context.Background(), root, q.ID); e != nil || ticket == nil || ticket.Ticket.Kind != askbudget.KindHire {
		t.Fatal("hire positive missing", ticket, e)
	}
	if b, e := ReadAskBudget(context.Background(), root, q.ID); e != nil || b != nil {
		t.Fatal("hire mislabeled ask", b, e)
	}
	if _, e := svc.Admit(context.Background(), root, askbudget.Request{ID: "eng_ask", Kind: askbudget.KindAsk, Units: 1}, askbudget.Policy{Limit: 24, WindowSeconds: 3600}); e != nil {
		t.Fatal(e)
	}
	b, e := ReadAskBudget(context.Background(), root, "eng_ask")
	if e != nil || b == nil || ValidateAskBudget(b) != nil || b.Ticket.CountBefore != 1 || b.Ticket.CountAfter != 2 || b.ChargedUnits == nil || *b.ChargedUnits != 1 {
		t.Fatal("historical mixed counts", b, e)
	}
	for _, bad := range []string{"unit", "scope", "charge", "source"} {
		copy := *b
		switch bad {
		case "unit":
			copy.CountUnit = "admitted_ask_attempt"
		case "scope":
			copy.PoolScope = "calls"
		case "charge":
			n := 2
			copy.ChargedUnits = &n
		case "source":
			copy.Source = "admission"
		}
		if ValidateAskBudget(&copy) == nil {
			t.Fatal("accepted wrong source fields", bad)
		}
	}
	uncertain := &AskBudget{Source: "uncertain", Uncertain: true, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope}
	if ValidateAskBudget(uncertain) != nil {
		t.Fatal("known uncertain dimensions refused")
	}
	n := 0
	uncertain.ChargedUnits = &n
	if ValidateAskBudget(uncertain) == nil {
		t.Fatal("invented durable zero")
	}
	d, e := askbudget.Evaluate(askbudget.Policy{Limit: 24, WindowSeconds: 3600, Off: true}, now, askbudget.Request{ID: "eng_off", Kind: askbudget.KindAsk, Units: 1}, askbudget.Evidence{})
	if e != nil {
		t.Fatal(e)
	}
	admission := &AskBudget{Source: "admission", Decision: &d}
	if ValidateAskBudget(admission) != nil || d.Mode != "off" || d.Enforced || d.ChargedUnits != 1 {
		t.Fatal(admission)
	}
	admission.CountUnit = admissionrecord.CountUnit
	if ValidateAskBudget(admission) == nil {
		t.Fatal("duplicate source-level admission fields accepted")
	}
}

func TestAskBudgetSourceSchemaRejectsCrossSourceExtras(t *testing.T) {
	now := time.Date(2026, 10, 17, 7, 0, 0, 0, time.UTC)
	d, e := askbudget.Evaluate(askbudget.Policy{Limit: 24, WindowSeconds: 3600}, now, askbudget.Request{ID: "eng_schema", Kind: askbudget.KindAsk, Units: 1}, askbudget.Evidence{})
	if e != nil {
		t.Fatal(e)
	}
	one := 1
	good := []AskBudget{{Source: "admission", Decision: &d}, {Source: "stored_ticket", Ticket: &askbudget.Ticket{ID: d.ID, AdmittedAt: d.EffectiveNow, Kind: askbudget.KindAsk, Units: 1, Mode: d.Mode, Limit: d.Limit, WindowSeconds: d.WindowSeconds, CountBefore: 0, CountAfter: 1}, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: &one}, {Source: "uncertain", Uncertain: true, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope}}
	for i := range good {
		if ValidateAskBudget(&good[i]) != nil {
			t.Fatal("positive", i)
		}
	}
	payload, _ := json.Marshal(map[string]interface{}{"schema": AskBudgetSchema(), "good": good})
	script := `const fs=require('fs'),Ajv=require('ajv').default;const p=JSON.parse(fs.readFileSync(0,'utf8')),v=new Ajv({strict:false}).compile(p.schema);for(const original of p.good){if(!v(original))throw Error(JSON.stringify(v.errors));const cases=[r=>r.extra=true];if(original.source==='admission'){cases.push(r=>r.count_unit='admitted_planned_provider_start',r=>delete r.decision.count_unit,r=>r.decision.pool_scope='calls',r=>r.decision.charged_units=2);}else{cases.push(r=>delete r.count_unit,r=>r.pool_scope='calls',r=>r.decision={});if(original.source==='uncertain')cases.push(r=>r.charged_units=0);else cases.push(r=>delete r.charged_units,r=>r.charged_units=2);}for(const change of cases){const r=JSON.parse(JSON.stringify(original));change(r);if(v(r))throw Error('cross-source schema accepted '+JSON.stringify(r));}}`
	cmd := exec.Command("node", "-e", script)
	cmd.Stdin = strings.NewReader(string(payload))
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
}
