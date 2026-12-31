package team

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const shipIt = `name: ship-it
description: Builds a change and has it checked.
starts: 8
lead: {seat: claude, role: planner}
members:
  builder: {run: hire, seat: codex, role: builder}
  reviewer: {run: ask, seat: gemini, role: critic}
  judge: {run: ask, seat: claude, role: critic}
`

type call struct{ member, request, review string }

type fakeRunner struct {
	lead  []string
	calls []call
	fail  map[string]string
}

func (f *fakeRunner) next() Run {
	text := f.lead[0]
	if len(f.lead) > 1 {
		f.lead = f.lead[1:]
	}
	return Run{ID: "eng_lead", Text: text}
}

func (f *fakeRunner) Start(_ context.Context, m Member, request, review string) Run {
	f.calls = append(f.calls, call{m.Name, request, review})
	if m.Name == LeadName {
		return f.next()
	}
	run := Run{ID: "eng_" + m.Name, Text: m.Name + " says so", Problem: f.fail[m.Name]}
	if m.Run == "hire" {
		run.Base, run.Head = "aaa", "bbb"
	}
	return run
}

func (f *fakeRunner) Continue(_ context.Context, m Member, id, message string) Run {
	f.calls = append(f.calls, call{m.Name + " again", message, id})
	return f.next()
}

func block(body string) string { return "Thinking.\n" + fence + "\n" + body + "\n```\n" }

func parsed(t *testing.T, text string) *Team {
	t.Helper()
	team, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return team
}

func TestALeadGetsAChangeBuiltReviewedAndJudgedUnderOneBudget(t *testing.T) {
	f := &fakeRunner{lead: []string{
		block(`{"launch":[{"member":"builder","request":"fix it"}]}`),
		block(`{"launch":[{"member":"reviewer","request":"look","review":"builder#1"},{"member":"judge","request":"decide","review":"builder#1"}]}`),
		block(`{"done":"Fixed, reviewed and accepted."}`),
	}}
	got := Execute(context.Background(), parsed(t, shipIt), "Fix the bug", f, nil)
	if got.Outcome != Done || got.Used != 6 || got.Summary != "Fixed, reviewed and accepted." {
		t.Fatalf("report = %+v", got)
	}
	var order []string
	for _, c := range f.calls {
		order = append(order, c.member+" "+c.review)
	}
	if want := "lead |builder |lead again eng_lead|reviewer aaa..bbb|judge aaa..bbb|lead again eng_lead"; strings.Join(order, "|") != want {
		t.Fatalf("calls = %q", order)
	}
	if last := f.calls[5].request; !strings.Contains(last, "reviewer says so") || !strings.Contains(last, "judge says so") {
		t.Fatalf("the lead was not told what they said: %s", last)
	}
}

func TestTheBudgetStopsALeadThatNeverFinishes(t *testing.T) {
	for name, answer := range map[string]string{
		"always launches": block(`{"launch":[{"member":"judge","request":"a"},{"member":"judge","request":"b"},{"member":"judge","request":"c"}]}`),
		"no block":        "I am still thinking.",
	} {
		for starts := minStarts; starts <= 9; starts++ {
			f := &fakeRunner{lead: []string{answer}}
			got := Execute(context.Background(), parsed(t, strings.Replace(shipIt, "starts: 8", fmt.Sprintf("starts: %d", starts), 1)), "x", f, nil)
			if got.Outcome != OutOfStarts || got.Used != starts || len(f.calls) != starts {
				t.Fatalf("%s with %d starts: used %d, called %d, %s", name, starts, got.Used, len(f.calls), got.Outcome)
			}
			if last := f.calls[len(f.calls)-1].member; last != "lead again" {
				t.Fatalf("%s with %d starts: the last one went to %q, not the lead", name, starts, last)
			}
		}
	}
}

func TestWhatALeadMayNotStart(t *testing.T) {
	for name, tc := range map[string]struct{ launch, reason string }{
		"not a member":         {`{"member":"root","request":"x"}`, "no such member"},
		"itself":               {`{"member":"lead","request":"x"}`, "no such member"},
		"nothing to do":        {`{"member":"judge","request":" "}`, "request must be"},
		"a run that never was": {`{"member":"judge","request":"x","review":"builder#1"}`, "has not run"},
		"a range of its own":   {`{"member":"judge","request":"x","review":"--unfenced"}`, "has not run"},
		"a review by a hire":   {`{"member":"builder","request":"x","review":"lead#1"}`, "only a member that runs as an ask"},
		"a review of an ask":   {`{"member":"judge","request":"x","review":"lead#1"}`, "left no change"},
	} {
		f := &fakeRunner{lead: []string{block(`{"launch":[` + tc.launch + `]}`), block(`{"done":"stopped"}`)}}
		got := Execute(context.Background(), parsed(t, shipIt), "x", f, nil)
		if len(f.calls) != 2 || got.Used != 2 || !strings.Contains(f.calls[1].request, tc.reason) {
			t.Errorf("%s: calls %+v", name, f.calls)
		}
	}
}

func TestAReplyIsOneStrictBlock(t *testing.T) {
	done := block(`{"done":"ok"}`)
	for name, text := range map[string]string{
		"malformed closer":      strings.Replace(done, "\n```\n", "\n```not-closed\n", 1),
		"repeated key":          block(`{"done":"yes","done":"no"}`),
		"ambiguous member":      block(`{"launch":[{"member":"judge","m\u0065mber":"builder","request":"check"}]}`),
		"wrong spelling":        block(`{"launch":[{"member":"judge","Member":"builder","request":"check"}]}`),
		"two blocks":            done + done,
		"unknown field":         block(`{"done":"ok","seat":"codex"}`),
		"a seat of its own":     block(`{"launch":[{"member":"judge","request":"x","seat":"codex"}]}`),
		"both":                  block(`{"done":"ok","launch":[{"member":"judge","request":"x"}]}`),
		"empty launch and done": block(`{"done":"ok","launch":[]}`),
		"neither":               block(`{}`),
		"two objects":           block(`{"done":"ok"} {"done":"no"}`),
		"not closed":            fence + "\n{\"done\":\"ok\"}",
		"too many":              block(`{"launch":[` + strings.Repeat(`{"member":"judge","request":"x"},`, maxLaunches) + `{"member":"judge","request":"x"}]}`),
	} {
		if got, err := parseReply(text); err == nil {
			t.Errorf("%s: accepted %+v", name, got)
		}
	}
	if got, err := parseReply(done); err != nil || got.Done != "ok" {
		t.Fatalf("one good block: %+v, %v", got, err)
	}
}

func TestAMemberThatFailsIsReportedToTheLead(t *testing.T) {
	f := &fakeRunner{fail: map[string]string{"builder": "quota ran out"}, lead: []string{block(`{"launch":[{"member":"builder","request":"x"}]}`), block(`{"done":"could not build"}`)}}
	got := Execute(context.Background(), parsed(t, shipIt), "x", f, nil)
	if got.Outcome != Done || !strings.Contains(f.calls[2].request, "quota ran out") || got.Steps[1].Problem == "" {
		t.Fatalf("report %+v, calls %+v", got, f.calls)
	}
}

func TestATeamFileStatesEverything(t *testing.T) {
	for name, change := range map[string][2]string{
		"unknown setting":     {"starts: 8", "starts: 8\nbudget: 9"},
		"too few starts":      {"starts: 8", "starts: 2"},
		"too many starts":     {"starts: 8", "starts: 1000"},
		"no starts":           {"starts: 8\n", ""},
		"a lead that writes":  {"lead: {", "lead: {run: hire, "},
		"no role":             {", role: builder", ""},
		"unknown run":         {"run: hire", "run: anything"},
		"a member named lead": {"builder: {", "lead: {"},
		"a member twice":      {"judge: {", "builder: {"},
	} {
		text := strings.Replace(shipIt, change[0], change[1], 1)
		if text == shipIt {
			t.Fatalf("%s: the change did not apply", name)
		}
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestATeamFileMayNameGeminiAgy(t *testing.T) {
	text := strings.Replace(shipIt, "seat: gemini", "seat: agy", 1)
	text = strings.Replace(text, "lead: {seat: claude", "lead: {seat: agy", 1)
	team := parsed(t, text)
	if got := team.Members["reviewer"].Seat; got != "gemini" {
		t.Errorf("reviewer runs on %q", got)
	}
	if team.Lead.Seat != "gemini" {
		t.Errorf("lead runs on %q", team.Lead.Seat)
	}
}
