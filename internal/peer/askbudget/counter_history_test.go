package askbudget

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func b1Ticket(id, mode string, before, after, limit int) Ticket {
	return Ticket{ID: id, AdmittedAt: "1970-01-01T00:01:40Z", Kind: KindAsk, Units: 1, Mode: mode, Limit: limit, WindowSeconds: 3600, CountBefore: before, CountAfter: after}
}
func TestB1MalformedAskCounterSnapshotsRefuse(t *testing.T) {
	p := Policy{Limit: 24, WindowSeconds: 3600}
	now := time.Unix(200, 0)
	q := Request{ID: "eng_new", Kind: KindAsk, Units: 1}
	for name, old := range map[string]Ticket{"valid_enforced": b1Ticket("eng_valid_enforced", ModeEnforced, 23, 24, 24), "valid_explicit_off_above_cap": b1Ticket("eng_valid_off", ModeOff, 100, 101, 1)} {
		t.Run(name, func(t *testing.T) {
			d, e := Evaluate(p, now, q, Evidence{Tickets: []Ticket{old}})
			if e != nil || !d.Admitted || d.CountBefore != 1 {
				t.Fatalf("positive evidence failed: decision=%+v err=%v", d, e)
			}
			t.Logf("positive accepted admitted=%v count_before=%d original_mode=%s original_count_after=%d original_limit=%d", d.Admitted, d.CountBefore, old.Mode, old.CountAfter, old.Limit)
		})
	}
	max := int(^uint(0) >> 1)
	for name, old := range map[string]Ticket{"enforced_100_to_101_limit24": b1Ticket("eng_bad_enforced", ModeEnforced, 100, 101, 24), "overflow_maxint_to_minint": b1Ticket("eng_bad_overflow", ModeOff, max, -max-1, 1), "impossible_off_200001_to_200002": b1Ticket("eng_bad_off", ModeOff, 200001, 200002, 1)} {
		t.Run(name, func(t *testing.T) {
			d, e := Evaluate(p, now, q, Evidence{Tickets: []Ticket{old}})
			if e == nil {
				t.Errorf("malformed original custody accepted: admitted=%v union_count=%d original_mode=%s original_before=%d original_after=%d original_limit=%d; expected budget_evidence_invalid", d.Admitted, d.CountBefore, old.Mode, old.CountBefore, old.CountAfter, old.Limit)
			} else if Code(e) != "budget_evidence_invalid" {
				t.Fatalf("wrong refusal %v", e)
			}
		})
	}
}

func TestStoreImpossibleAskCounterRefusesWithoutRewrite(t *testing.T) {
	root := t.TempDir()
	old := b1Ticket("eng_bad_enforced", ModeEnforced, 100, 101, 24)
	data, e := json.Marshal(map[string]interface{}{"version": 1, "high_water": "1970-01-01T00:01:40Z", "tickets": []Ticket{old}})
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, stateName)
	if e = os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	_, e = (Service{Clock: func() time.Time { return time.Unix(200, 0) }}).Admit(context.Background(), root, Request{ID: "eng_new", Kind: KindAsk, Units: 1}, Policy{Limit: 24, WindowSeconds: 3600})
	requireCode(t, e, "budget_evidence_invalid")
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(data, after) {
		t.Fatal("invalid history was rewritten", e)
	}
}
