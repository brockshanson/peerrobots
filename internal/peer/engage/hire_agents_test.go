package engage

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

func TestTheJudgePicksBetweenDifferentAgents(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	codex := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	claude := &fakeLauncher{seat: "claude", invokeEnv: successEnvelope(t)}
	judge := &watchingJudge{}
	opts.Judge = judge
	opts.Agents = []HireAgent{
		{Seat: "codex", ModelRequested: "one", EffortRequested: "high", Launcher: codex},
		{Seat: "claude", ModelRequested: "two", Launcher: claude},
	}
	mint, err := MintHire(context.Background(), opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if parent.Seat != "codex,claude" || parent.ModelRequested != "" || parent.EffortRequested != "" || parent.Voices != 2 || strings.Contains(parent.Name, ",") {
		t.Errorf("the hire's record is %+v", parent)
	}
	for i, launcher := range []*fakeLauncher{codex, claude} {
		id := mint.Voices[i].EngagementID
		row, err := registry.Load(opts.RegistryRoot, id)
		if err != nil {
			t.Fatal(err)
		}
		if a := opts.Agents[i]; row.Seat != a.Seat || row.ModelRequested != a.ModelRequested || row.EffortRequested != a.EffortRequested {
			t.Errorf("attempt %d is %s %q %q", i, row.Seat, row.ModelRequested, row.EffortRequested)
		}
		if _, err := ResumeHire(context.Background(), id, opts, launcher); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(launcher.capturedBrief, opts.Brief) {
			t.Errorf("attempt %d got the brief %q", i, launcher.capturedBrief)
		}
	}
	if len(judge.seen) != 2 || judge.seen[0].Seat != "codex" || judge.seen[1].Seat != "claude" {
		t.Fatalf("the judge saw %+v", judge.seen)
	}
	if prompt, _ := gate.Prompt(judge.seen, 100<<10); strings.Contains(prompt, "seat=") {
		t.Errorf("the judge is told who made each attempt:\n%s", prompt)
	}
	result, err := LoadParentHire(opts, mint.EngagementID)
	if err != nil || result.GateDecision == nil || result.GateDecision.WinnerIndex != 1 {
		t.Errorf("result %+v, %v", result, err)
	}
}

func TestNothingStartsWhenOneAgentCannotBeHired(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.Agents = []HireAgent{
		{Seat: "codex", Launcher: &fakeLauncher{seat: "codex"}},
		{Seat: "claude", Launcher: &fakeLauncher{seat: "claude", fsHonorOnly: true}},
	}
	_, err := MintHire(context.Background(), opts, nil)
	var unavailable *HireAgentUnavailableError
	if !errors.As(err, &unavailable) || unavailable.Seat != "claude" {
		t.Fatalf("err = %v", err)
	}
	if left := registryRowFilesForTest(t, opts.RegistryRoot); len(left) != 0 {
		t.Errorf("the refused hire left records: %v", left)
	}
}

func TestEachAgentsNotesAreShownWithItsName(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	var said bytes.Buffer
	opts.Stderr = &said
	opts.Agents = []HireAgent{
		{Seat: "codex", Launcher: &fakeLauncher{seat: "codex"}},
		{Seat: "codex", Launcher: &fakeLauncher{seat: "codex"}},
		{Seat: "claude", Launcher: &fakeLauncher{seat: "claude"}},
	}
	if _, err := MintHire(context.Background(), opts, nil); err != nil {
		t.Fatal(err)
	}
	for _, seat := range []string{"codex", "claude"} {
		if n := strings.Count(said.String(), "peer: "+seat+": peer cannot keep this agent's reads"); n != 1 {
			t.Errorf("the note about %s is shown %d times:\n%s", seat, n, said.String())
		}
	}
}

func TestPolicyCapsTheModelOfEachAgent(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.Getenv = policyEnv(t, nil)
	setPolicy(t, opts.Getenv, "model: {codex: [good]}\n")
	codex := func(model string) HireAgent {
		return HireAgent{Seat: "codex", ModelRequested: model, Launcher: newRoleLauncher(t)}
	}
	opts.JudgeChoice = &HireJudge{Seat: "codex", Model: "good"}
	opts.Agents = []HireAgent{codex("good"), codex("bad")}
	_, err := MintHire(context.Background(), opts, nil)
	wantRefusal(t, err, role.CodeModelOverPolicy, "model")
	opts.Agents = []HireAgent{codex("good"), codex("good")}
	if _, err := MintHire(context.Background(), opts, nil); err != nil {
		t.Error(err)
	}
}
