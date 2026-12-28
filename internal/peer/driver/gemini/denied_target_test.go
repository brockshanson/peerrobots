package gemini

import (
	"os"
	"strings"
	"testing"
)

func TestParseStreamEnvelope_DeniedTargetFromStepFrame(t *testing.T) {
	raw, err := os.ReadFile("testdata/agy-denied-read-git-1.5.25.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	env, err := parseStreamEnvelope(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(env.DeniedActions) != 1 || env.Response != "" {
		t.Fatalf("fixture drifted: denied=%v response=%q", env.DeniedActions, env.Response)
	}
	want := "read_file(/work/wt/.git)"
	if len(env.deniedTargets) != 1 || env.deniedTargets[0] != want {
		t.Fatalf("deniedTargets = %v, want [%s]", env.deniedTargets, want)
	}
	msg := describeDenial(env)
	for _, sub := range []string{"read_file (ReadFile)", want, ".git", "outside the worktree"} {
		if !strings.Contains(msg, sub) {
			t.Errorf("describeDenial = %q, missing %q", msg, sub)
		}
	}
}

func TestDeniedTargetFromFrame_IgnoresOtherErrors(t *testing.T) {
	cases := []*stepUpdate{
		nil,
		{State: "DONE", ToolInfo: map[string]interface{}{"error": map[string]interface{}{"message": `permission check failed for read_file "/x"`}}},
		{State: "ERROR", ToolInfo: map[string]interface{}{"error": map[string]interface{}{"message": "file not found"}}},
		{State: "ERROR"},
	}
	for i, c := range cases {
		if got := deniedTargetFromFrame(c); got != "" {
			t.Errorf("case %d: got %q, want empty", i, got)
		}
	}
}

func TestDescribeDenial_JSONEnvelopeHasHintWithoutTargets(t *testing.T) {
	msg := describeDenial(&agyEnvelope{DeniedActions: []agyDeniedAction{{Action: "read_file", DisplayName: "ReadFile"}}})
	if strings.Contains(msg, "denied:") || !strings.Contains(msg, "outside the worktree") {
		t.Fatalf("describeDenial = %q", msg)
	}
}
