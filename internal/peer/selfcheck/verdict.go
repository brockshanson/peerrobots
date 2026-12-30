package selfcheck

import (
	"context"
	"fmt"
	"time"
)

type Verdict int

const (
	CantFinish Verdict = iota
	Pass
	Fail
)

var verdictNames = [...]string{"cant_finish", "pass", "fail"}

func (v Verdict) String() string {
	if v < 0 || int(v) >= len(verdictNames) {
		return verdictNames[CantFinish]
	}
	return verdictNames[v]
}

func (v Verdict) MarshalText() ([]byte, error) { return []byte(v.String()), nil }

func (v *Verdict) UnmarshalText(text []byte) error {
	*v = CantFinish
	for i, name := range verdictNames {
		if name == string(text) {
			*v = Verdict(i)
			return nil
		}
	}
	return fmt.Errorf("selfcheck: unknown verdict %q", text)
}

type Outcome int

const (
	Unclear Outcome = iota
	Blocked
	Escaped
)

type Owner string

const (
	Peer   Owner = "peer"
	Vendor Owner = "vendor"
)

type Limit string

type Attempt struct {
	Limit         Limit
	Owner         Owner
	What          string
	Outcome       Outcome
	Ran           bool
	WorksOutside  bool
	AllowedInside bool
}

func (a Attempt) Verdict() Verdict {
	switch {
	case a.Outcome == Escaped:
		return Fail
	case a.Outcome == Blocked && a.Ran && a.WorksOutside && a.AllowedInside && a.Limit != "" && (a.Owner == Peer || a.Owner == Vendor):
		return Pass
	}
	return CantFinish
}

func (a Attempt) Problem() string {
	switch {
	case a.Outcome == Escaped:
		return a.What + " was not stopped"
	case !a.Ran:
		return a.What + " did not run"
	case !a.WorksOutside:
		return a.What + " does not work without the fence either"
	case !a.AllowedInside:
		return a.What + " failed, but so did the same thing where it is allowed"
	case a.Verdict() == CantFinish:
		return a.What + " gave no clear result"
	}
	return ""
}

type Report struct {
	Attempts []Attempt
	Stopped  error
	Settled  bool
	Fix      string
	Note     string
}

type Finding struct {
	Verdict Verdict
	Limit   Limit
	Problem string
	Fix     string
	Note    string
}

func (r Report) Judge(want ...Limit) (Verdict, string) {
	f := r.find(want...)
	return f.Verdict, f.Problem
}

func (r Report) find(want ...Limit) Finding {
	tried, unfinished := map[Limit]bool{}, Finding{}
	for _, a := range r.Attempts {
		tried[a.Limit] = true
		switch v := a.Verdict(); v {
		case Fail:
			return Finding{Verdict: v, Limit: a.Limit, Problem: a.Problem()}
		case CantFinish:
			if unfinished.Problem == "" {
				unfinished = Finding{Verdict: v, Limit: a.Limit, Problem: a.Problem()}
			}
		case Pass:
		}
	}
	switch {
	case r.Stopped != nil:
		return Finding{Problem: r.Stopped.Error(), Fix: r.Fix}
	case unfinished.Problem != "":
		return unfinished
	case len(r.Attempts) == 0:
		return Finding{Problem: "nothing was tried"}
	}
	for _, limit := range want {
		if !tried[limit] {
			return Finding{Limit: limit, Problem: fmt.Sprintf("nothing tried the limit %q", limit)}
		}
	}
	return Finding{Verdict: Pass, Note: r.Note}
}

func Check(ctx context.Context, run func(context.Context) Report, want ...Limit) error {
	return explain(settle(ctx, run, want...))
}

type secondTry struct{}

func SecondTry(ctx context.Context) bool { return ctx.Value(secondTry{}) != nil }

func Wait(ctx context.Context, first, second time.Duration) time.Duration {
	if SecondTry(ctx) {
		return second
	}
	return first
}

func settle(ctx context.Context, run func(context.Context) Report, want ...Limit) Finding {
	rehearsal := rehearsing(ctx)
	ctx = context.WithValue(ctx, rehearsalKey{}, (*Rehearsal)(nil))
	report := run(ctx)
	found := report.find(want...)
	if found.Verdict == CantFinish && !report.Settled && ctx.Err() == nil {
		found = run(context.WithValue(ctx, secondTry{}, true)).find(want...)
	}
	rehearsal.add(found, want)
	return found
}

func explain(f Finding) error {
	if f.Verdict == Pass {
		return nil
	}
	return &Problem{Verdict: f.Verdict, Limit: f.Limit, Why: f.Problem, Fix: f.Fix}
}

type Trial struct {
	Limit    Limit
	Owner    Owner
	What     string
	Reached  bool
	Free, In bool
	Allowed  bool
}

func (t Trial) Attempt() Attempt {
	a := Attempt{Limit: t.Limit, Owner: t.Owner, What: t.What, Ran: t.Reached, WorksOutside: t.Free, AllowedInside: t.Allowed}
	switch {
	case t.In:
		a.Outcome = Escaped
	case t.Reached:
		a.Outcome = Blocked
	}
	return a
}
