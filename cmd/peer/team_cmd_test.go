package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/team"
)

const teamFixture = `name: ship-it
description: Builds a change and has it checked.
starts: 8
lead: {seat: codex, role: critic}
members:
  builder: {run: hire, seat: codex, role: builder}
  reviewer: {run: ask, seat: codex, role: critic}
`

func TestTeamRefusesWholeBeforeAnyoneStarts(t *testing.T) {
	starts, root := roleHarness(t, true)
	writeConfigFile(t, "teams/ship-it.yaml", teamFixture)
	if code, out, errout := runPeer(t, "team", "check", "ship-it"); code != exitOK || strings.Count(out, " runs\n") != 3 {
		t.Fatalf("check: exit %d\n%s%s", code, out, errout)
	}
	writeConfigFile(t, "roles/reader.md", readBoundRole)
	writeConfigFile(t, "teams/ship-it.yaml", strings.Replace(teamFixture, "reviewer: {run: ask, seat: codex, role: critic}", "reviewer: {run: ask, seat: codex, role: reader}", 1))
	for _, args := range [][]string{{"team", "check", "ship-it"}, {"team", "run", "ship-it", "fix it"}} {
		code, out, errout := runPeer(t, args...)
		if code != exitRefused || !strings.Contains(out+errout, "reviewer") || !strings.Contains(out+errout, "refused: read limit") {
			t.Fatalf("%v: exit %d\n%s%s", args, code, out, errout)
		}
	}
	wantNoState(t, root, starts)
}

func TestTeamMembersAreStartedInTheLeadsNameAndItsCallersLimits(t *testing.T) {
	const lead = "eng_01arz3ndektsv4rrffq69g5fav"
	t.Setenv(role.EnvCallerID, "")
	t.Setenv(role.EnvCallerLimits, "")
	narrow := role.UnstatedLimits()
	for name, limits := range map[string]role.Limits{"no caller": nil, "a caller": narrow} {
		var calls [][]string
		var callers []role.Caller
		r := &teamRunner{limits: limits, exec: func(_ context.Context, env []string, stdin string, args ...string) (string, string, error) {
			calls = append(calls, args)
			caller, err := role.CallerFrom(func(k string) string {
				for _, kv := range slices.Backward(env) {
					if v, ok := strings.CutPrefix(kv, k+"="); ok {
						return v
					}
				}
				return ""
			})
			if err != nil {
				t.Fatal(err)
			}
			callers = append(callers, caller)
			return `{"engagement_id":"` + lead + `","status":"success","response_text":"ok"}`, "", nil
		}}
		r.Start(context.Background(), team.Member{Name: team.LeadName, Run: "ask", Seat: "claude", Role: "planner"}, "goal", "")
		r.Start(context.Background(), team.Member{Name: "judge", Run: "ask", Seat: "gemini", Role: "critic"}, "--unfenced", "a..b")
		if got := strings.Join(calls[1], " "); got != "ask gemini --role critic --json --review a..b -" {
			t.Fatalf("%s: argv %q", name, got)
		}
		if callers[0].ID != "" || callers[1].ID != lead {
			t.Fatalf("%s: callers %+v", name, callers)
		}
		if limits != nil && callers[1].Limits.Within(limits) != "" {
			t.Fatalf("%s: a member may have more than the peer that started the team: %v", name, callers[1].Limits)
		}
	}
}

func TestATeamCallThatFailsIsAProblemNotAnAnswer(t *testing.T) {
	for name, out := range map[string]string{
		"an error object":    `{"budget":null,"kind":"cli_error","error":{"code":"x","message":"no quota"}}`,
		"failed with output": `{"engagement_id":"eng_x","status":"error","response_text":"part of an answer"}`,
		"no answer":          `{"engagement_id":"eng_x","status":"failed","response_text":""}`,
		"not JSON":           `oops`,
		"nothing":            ``,
	} {
		r := &teamRunner{exec: func(context.Context, []string, string, ...string) (string, string, error) { return out, "", nil }}
		if run := r.Start(context.Background(), team.Member{Name: "judge", Run: "ask"}, "x", ""); run.Problem == "" {
			t.Errorf("%s: %+v", name, run)
		}
	}
}
