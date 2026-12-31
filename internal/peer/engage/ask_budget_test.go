package engage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

type admissionFenceWitness struct {
	*fakeLauncher
	calls int
}

func (l *admissionFenceWitness) Fence(r fence.Request) (fence.Profile, error) {
	l.calls++
	return l.fakeLauncher.Fence(r)
}

func wrappedBudgetCode(e error) string {
	var b *askbudget.Error
	if errors.As(e, &b) {
		return b.Code
	}
	return ""
}
func budgetFixtureOptions(t *testing.T, limit string) AskOptions {
	o := testOpts(t, "fixture only")
	o.BudgetGetenv = func(k string) string {
		if k == "PEER_ASK_LIMIT" {
			return limit
		}
		return ""
	}
	o.BudgetClock = func() time.Time { return time.Date(2026, 10, 17, 1, 2, 3, 900000000, time.UTC) }
	return o
}
func TestAskAdmissionBeforeEveryPreparationEffect(t *testing.T) {
	o := budgetFixtureOptions(t, "1")
	l := &admissionFenceWitness{fakeLauncher: &fakeLauncher{seat: "codex"}}
	first, e := MintAskContext(context.Background(), o, l)
	if e != nil || first.Budget == nil || !first.Budget.Decision.Admitted {
		t.Fatalf("positive mint: %+v %v", first, e)
	}
	root := t.TempDir()
	o.ScratchRoot = filepath.Join(root, "scratch")
	o.BlobRoot = filepath.Join(root, "blob")
	o.LogDir = filepath.Join(root, "events")
	o.EnvelopeRoot = filepath.Join(root, "envelopes")
	_, e = Ask(context.Background(), o, l)
	var typed *askbudget.Error
	var tx *AskTransactionError
	if !errors.As(e, &typed) || typed.Code != "budget_exceeded" || !errors.As(e, &tx) || tx.EngagementID != "" || tx.Budget.Decision.Admitted {
		t.Fatalf("denial lost typed custody: %#v %v", tx, e)
	}
	for _, p := range []string{o.ScratchRoot, o.BlobRoot, o.LogDir, o.EnvelopeRoot} {
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			t.Errorf("denial prepared %s: %v", p, e)
		}
	}
	rows, _ := filepath.Glob(filepath.Join(o.RegistryRoot, "eng_*.json"))
	if len(rows) != 1 || l.calls != 1 || l.capturedBrief != "" {
		t.Fatalf("denial crossed boundary rows=%d invoke=%d", len(rows), l.calls)
	}
}
func TestAskAdmissionRetainedOnPreparationFailure(t *testing.T) {
	o := budgetFixtureOptions(t, "1")
	os.WriteFile(o.ScratchRoot, []byte("block"), 0600)
	_, e := MintAskContext(context.Background(), o, &fakeLauncher{seat: "codex"})
	var tx *AskTransactionError
	if !errors.As(e, &tx) || tx.EngagementID == "" || tx.Budget == nil || !tx.Budget.Decision.Admitted {
		t.Fatalf("missing charged orphan: %+v %v", tx, e)
	}
	ticket, e := (askbudget.Service{}).Lookup(context.Background(), o.RegistryRoot, tx.EngagementID)
	if e != nil || ticket == nil {
		t.Fatalf("lost orphan ticket: %v", e)
	}
	_, e = MintAskContext(context.Background(), o, &fakeLauncher{seat: "codex"})
	if wrappedBudgetCode(e) != "budget_exceeded" {
		t.Fatalf("preparation failure refunded: %v", e)
	}
}
func TestAskResumeLookupNeverReadmits(t *testing.T) {
	o := budgetFixtureOptions(t, "1")
	l := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{EnvelopeVersion: envelope.Version, Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("fixture"), Usage: envelope.UnreportedUsage()}}
	r, e := MintAskContext(context.Background(), o, l)
	if e != nil {
		t.Fatal(e)
	}
	before, e := (askbudget.Service{}).Lookup(context.Background(), o.RegistryRoot, r.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	resumed, e := ResumeAsk(context.Background(), r.EngagementID, o, l)
	var tx *AskTransactionError
	var b *AskBudget
	if resumed != nil {
		b = resumed.Budget
	} else if errors.As(e, &tx) {
		b = tx.Budget
	}
	if b == nil || b.Source != "stored_ticket" {
		t.Fatalf("resume lost original ticket: %+v %v", b, e)
	}
	after, e := (askbudget.Service{}).Lookup(context.Background(), o.RegistryRoot, r.EngagementID)
	if e != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("resume changed charge: %v", e)
	}
	_, e = MintAskContext(context.Background(), o, l)
	if wrappedBudgetCode(e) != "budget_exceeded" {
		t.Fatalf("double/missing admission: %v", e)
	}
}
func TestAskAdmissionOffAndConfigurationFailure(t *testing.T) {
	for _, limit := range []string{"off", "bad"} {
		t.Run(limit, func(t *testing.T) {
			o := budgetFixtureOptions(t, limit)
			r, e := MintAskContext(context.Background(), o, &fakeLauncher{seat: "codex"})
			if limit == "bad" {
				if wrappedBudgetCode(e) != "budget_config_invalid" {
					t.Fatal(e)
				}
				if _, e := os.Stat(o.RegistryRoot); !os.IsNotExist(e) {
					t.Fatalf("invalid config wrote store: %v", e)
				}
				return
			}
			if e != nil || r.Budget.Decision.Mode != "off" || r.Budget.Decision.Enforced {
				t.Fatalf("off hidden: %+v %v", r, e)
			}
			if e = ValidateAskBudget(r.Budget); e != nil {
				t.Fatal(e)
			}
		})
	}
}
func TestAskBudgetSchemaCopies(t *testing.T) {
	canonical := AskBudgetSchema()
	for _, name := range []string{"peer-ask-output.v1.json", "peer-result.v1.json"} {
		raw, e := os.ReadFile(filepath.Join("..", "..", "..", "schemas", name))
		if e != nil {
			t.Fatal(e)
		}
		var value map[string]interface{}
		if e := json.Unmarshal(raw, &value); e != nil {
			t.Fatal(e)
		}
		hits := 0
		var walk func(interface{})
		walk = func(v interface{}) {
			switch x := v.(type) {
			case map[string]interface{}:
				if v, ok := x["budget"]; ok {
					schema := v.(map[string]interface{})
					if ref, ok := schema["$ref"].(string); ok {
						schema, _ = value["$defs"].(map[string]interface{})[strings.TrimPrefix(ref, "#/$defs/")].(map[string]interface{})
					}
					variants, _ := schema["anyOf"].([]interface{})
					if len(variants) != 2 || !reflect.DeepEqual(variants[1], canonical) {
						t.Errorf("schema drift %s", name)
					}
					hits++
				}
				for _, child := range x {
					walk(child)
				}
			case []interface{}:
				for _, child := range x {
					walk(child)
				}
			}
		}
		walk(value)
		if hits == 0 {
			t.Fatalf("missing budget in %s", name)
		}
	}
}
func TestAskBudgetProjectionRejectsFabricatedCustody(t *testing.T) {
	o := budgetFixtureOptions(t, "1")
	r, e := MintAskContext(context.Background(), o, &fakeLauncher{seat: "codex"})
	if e != nil {
		t.Fatal(e)
	}
	if ValidateAskBudget(r.Budget) != nil {
		t.Fatal("positive projection invalid")
	}
	for _, change := range []func(*askbudget.Decision){func(d *askbudget.Decision) { d.ID = strings.Repeat("X", 10000) }, func(d *askbudget.Decision) { d.RetryAt = strings.Repeat("X", 10000) }, func(d *askbudget.Decision) { d.CountAfter = 101 }, func(d *askbudget.Decision) { d.EffectiveNow = "2026-10-17T01:02:03.9Z" }} {
		d := *r.Budget.Decision
		change(&d)
		b := &AskBudget{Source: "admission", Decision: &d}
		if ValidateAskBudget(b) == nil {
			t.Fatalf("accepted fabricated projection %+v", d)
		}
	}
}
