package askbudget

import (
	"strings"
	"testing"
	"time"
)

func at(n int64) time.Time  { return time.Unix(n, 0).UTC() }
func req(id string) Request { return Request{id, KindAsk, 1} }
func policy(n int) Policy   { return Policy{Limit: n, WindowSeconds: 3600} }
func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || Code(err) != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}
func TestConfigDefaultsAndInvalidFailClosed(t *testing.T) {
	p, e := ParseConfig(func(string) string { return "" })
	if e != nil || p.Limit != 24 || p.WindowSeconds != 3600 || p.Off {
		t.Fatal(p, e)
	}
	for _, zero := range []string{"0", " 0 "} {
		p, e = ParseConfig(func(string) string { return zero })
		if e != nil || p.Limit != 24 || p.WindowSeconds != 3600 {
			t.Fatal(p, e)
		}
	}
	p, e = ParseConfig(func(k string) string {
		if k == "PEER_ASK_LIMIT" {
			return " off "
		}
		return "60"
	})
	if e != nil || !p.Off || p.WindowSeconds != 60 {
		t.Fatal(p, e)
	}
	for _, v := range []string{"-1", "OFF", "1.1", "unknown", "100001", strings.Repeat("9", 40)} {
		_, e = ParseConfig(func(k string) string {
			if k == "PEER_ASK_LIMIT" {
				return v
			}
			return ""
		})
		requireCode(t, e, "budget_config_invalid")
	}
	_, e = ParseConfig(func(k string) string {
		if k == "PEER_ASK_LIMIT" {
			return "off"
		}
		return "604801"
	})
	requireCode(t, e, "budget_config_invalid")
}
func ticket(id string, n int64) Ticket {
	return Ticket{ID: id, AdmittedAt: stamp(at(n)), Kind: KindAsk, Units: 1, Mode: ModeEnforced, Limit: 1, WindowSeconds: 3600, CountAfter: 1}
}
func TestEvaluateUnionPrecisionKindsAndExpiry(t *testing.T) {
	ev := Evidence{HighWater: stamp(at(100)), Tickets: []Ticket{ticket("eng_one", 100)}, Rows: []Row{{"eng_one", "ask", stamp(at(100))}, {"eng_parent", "hire", stamp(at(101))}, {"eng_voice", "hire", stamp(at(101))}, {"eng_oldask", "ask", stamp(at(99))}}}
	d, e := Evaluate(policy(2), at(101), req("eng_two"), ev)
	requireCode(t, e, "budget_exceeded")
	if d.CountBefore != 2 {
		t.Fatal(d)
	}
	d, e = Evaluate(policy(2), at(3700), req("eng_two"), ev)
	if e != nil || !d.Admitted || d.CountBefore != 0 {
		t.Fatal(d, e)
	}
	// Canonical rows omit fractional seconds. Ticket charging uses that precision.
	d, e = Evaluate(policy(3), at(101).Add(900*time.Millisecond), req("eng_two"), ev)
	if e != nil || d.EffectiveNow != stamp(at(101)) {
		t.Fatal(d, e)
	}
	ev.Rows[1].Verb = ""
	_, e = Evaluate(policy(3), at(101), req("eng_two"), ev)
	requireCode(t, e, "budget_evidence_invalid")
}
func TestEvaluateDuplicateDoesNotGrantOrRefresh(t *testing.T) {
	ev := Evidence{HighWater: stamp(at(100)), Tickets: []Ticket{ticket("eng_one", 100)}}
	for _, off := range []bool{false, true} {
		p := policy(24)
		p.Off = off
		d, e := Evaluate(p, at(101), req("eng_one"), ev)
		requireCode(t, e, "budget_already_admitted")
		if d.Admitted {
			t.Fatal("duplicate granted")
		}
		if ev.Tickets[0].AdmittedAt != stamp(at(100)) {
			t.Fatal("refreshed")
		}
	}
	ev.Tickets = nil
	ev.Rows = []Row{{"eng_one", "ask", stamp(at(100))}}
	_, e := Evaluate(policy(24), at(101), req("eng_one"), ev)
	requireCode(t, e, "budget_already_admitted")
}
func TestEvaluateClockAndEvidence(t *testing.T) {
	ev := Evidence{HighWater: stamp(at(200)), Tickets: []Ticket{ticket("eng_one", 100)}}
	d, e := Evaluate(policy(1), at(150), req("eng_two"), ev)
	requireCode(t, e, "budget_exceeded")
	if !d.ClockClamped || d.EffectiveNow != stamp(at(200)) {
		t.Fatal(d)
	}
	p := policy(1)
	p.Off = true
	d, e = Evaluate(p, at(150), req("eng_two"), ev)
	if e != nil || d.Mode != "off" || d.Enforced || !d.Admitted {
		t.Fatal(d, e)
	}
	for _, bad := range []Ticket{ticket("eng_bad", 201), {ID: "eng_one"}, ticket("../x", 100)} {
		_, e = Evaluate(p, at(200), req("eng_two"), Evidence{Tickets: []Ticket{bad}})
		requireCode(t, e, "budget_evidence_invalid")
	}
	_, e = Evaluate(p, at(200), Request{"eng_two", "hire", 1}, Evidence{})
	requireCode(t, e, "budget_config_invalid")
}
