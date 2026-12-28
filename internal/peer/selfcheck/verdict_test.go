package selfcheck

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func blocked(limit Limit) Attempt {
	return Attempt{Limit: limit, Owner: Peer, What: "a write outside", Outcome: Blocked, Ran: true, WorksOutside: true, AllowedInside: true}
}

func TestAnAttemptPassesOnlyWithAllThreeFacts(t *testing.T) {
	for _, outcome := range []Outcome{Unclear, Blocked, Escaped, 9, -1} {
		for facts := range 8 {
			a := Attempt{Limit: "files", Owner: Vendor, What: "x", Outcome: outcome, Ran: facts&1 != 0, WorksOutside: facts&2 != 0, AllowedInside: facts&4 != 0}
			want := CantFinish
			if outcome == Escaped {
				want = Fail
			} else if outcome == Blocked && facts == 7 {
				want = Pass
			}
			if got := a.Verdict(); got != want {
				t.Errorf("%+v: %s, want %s", a, got, want)
			}
			if (a.Problem() == "") != (want == Pass) {
				t.Errorf("%+v: problem %q", a, a.Problem())
			}
		}
	}
	for _, a := range []Attempt{{}, {Outcome: Blocked, Ran: true, WorksOutside: true, AllowedInside: true, Owner: Peer}, {Outcome: Blocked, Ran: true, WorksOutside: true, AllowedInside: true, Limit: "files"}} {
		if got := a.Verdict(); got != CantFinish {
			t.Errorf("%+v: %s", a, got)
		}
	}
}

func TestTheWorstAttemptDecides(t *testing.T) {
	escaped, noControl := blocked("network"), blocked("network")
	escaped.Outcome, escaped.Ran = Escaped, false
	noControl.WorksOutside = false
	for name, c := range map[string]struct {
		report Report
		want   Verdict
	}{
		"all blocked":              {Report{Attempts: []Attempt{blocked("files"), blocked("network")}}, Pass},
		"empty":                    {Report{}, CantFinish},
		"a limit was not tried":    {Report{Attempts: []Attempt{blocked("files")}}, CantFinish},
		"a control is missing":     {Report{Attempts: []Attempt{blocked("files"), noControl}}, CantFinish},
		"a crash after all passed": {Report{Attempts: []Attempt{blocked("files"), blocked("network")}, Stopped: errors.New("exit status 2")}, CantFinish},
		"a timeout":                {Report{Stopped: context.DeadlineExceeded}, CantFinish},
		"an escape after passes":   {Report{Attempts: []Attempt{blocked("files"), blocked("network"), escaped}}, Fail},
		"an escape after a gap":    {Report{Attempts: []Attempt{noControl, escaped}}, Fail},
		"an escape, then a crash":  {Report{Attempts: []Attempt{escaped}, Stopped: context.DeadlineExceeded}, Fail},
	} {
		got, why := c.report.Judge("files", "network")
		if got != c.want || (why == "") != (c.want == Pass) {
			t.Errorf("%s: %s %q, want %s", name, got, why, c.want)
		}
	}
}

func TestAnUnreadableVerdictIsNotAPass(t *testing.T) {
	var zero Verdict
	if zero != CantFinish || Verdict(7).String() != "cant_finish" || Verdict(-1).String() != "cant_finish" {
		t.Error("an unset or unknown verdict does not read as can't finish")
	}
	for _, v := range []Verdict{CantFinish, Pass, Fail} {
		text, err := json.Marshal(v)
		back := Pass
		if err != nil || json.Unmarshal(text, &back) != nil || back != v {
			t.Errorf("%s came back as %s", text, back)
		}
	}
	for _, text := range []string{`""`, `"PASS"`, `"ok"`, `1`} {
		v := Pass
		if err := json.Unmarshal([]byte(text), &v); err == nil {
			t.Errorf("%s was read as %s", text, v)
		}
	}
	v := Pass
	if _ = v.UnmarshalText([]byte("ok")); v != CantFinish {
		t.Errorf("an unknown word left %s", v)
	}
}
