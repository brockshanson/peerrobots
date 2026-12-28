package askbudget

import (
	"testing"
)

func TestImpossibleAskCounterSnapshotsRefuse(t *testing.T) {
	max := int(^uint(0) >> 1)
	cases := map[string]Ticket{}
	impossible := ticket("eng_old", 100)
	impossible.Limit = 24
	impossible.CountBefore = 100
	impossible.CountAfter = 101
	cases["enforced_over_limit"] = impossible
	overflow := ticket("eng_old", 100)
	overflow.Mode = ModeOff
	overflow.CountBefore = max
	overflow.CountAfter = -max - 1
	cases["integer_overflow"] = overflow
	impossible = ticket("eng_old", 100)
	impossible.Mode = ModeOff
	impossible.CountBefore = 200001
	impossible.CountAfter = 200002
	cases["impossible_off_counter"] = impossible
	for name, old := range cases {
		t.Run(name, func(t *testing.T) {
			_, e := Evaluate(policy(24), at(200), req("eng_new"), Evidence{Tickets: []Ticket{old}})
			requireCode(t, e, "budget_evidence_invalid")
		})
	}
	old := ticket("eng_off", 100)
	old.Mode = ModeOff
	old.CountBefore = 100
	old.CountAfter = 101
	d, e := Evaluate(policy(24), at(200), req("eng_new"), Evidence{Tickets: []Ticket{old}})
	if e != nil || d.CountBefore != 1 {
		t.Fatal("valid off evidence refused", d, e)
	}
}
