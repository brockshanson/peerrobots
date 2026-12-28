package claude_test

import (
	"fmt"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/harness"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestHonorReasonTally(t *testing.T) {
	tally := map[fence.HonorReason]int{}
	total := 0
	count := func(seat string, ceil map[fence.Slat]fence.SlatProfile) {
		if findings := fence.CheckHonorReasons(ceil); len(findings) != 0 {
			t.Errorf("%s: honor_reason findings: %v", seat, findings)
		}
		for _, slat := range fence.AllSlats {
			sp := ceil[slat]
			if sp.Enforcement == fence.Honor && sp.HonorReason != "" {
				tally[sp.HonorReason]++
				total++
			}
			for _, sub := range sp.SubClaims {
				if sub.Enforcement == fence.Honor && sub.HonorReason != "" {
					tally[sub.HonorReason]++
					total++
				}
			}
		}
	}

	for _, platform := range []string{"darwin", "plan9"} {
		d := claude.New(claude.Config{Platform: platform})
		granted, err := d.Fence(fence.MinimalRequest())
		if err != nil {
			t.Fatalf("claude Fence(%s): %v", platform, err)
		}
		count(fmt.Sprintf("claude/%s", platform), granted)
	}

	count("harness/unrestricted", harness.DeriveCeiling(&harness.AgentDefinition{
		Type: "critic", Restricted: false, Closure: harness.ClosedAllowlist,
	}))
	count("harness/closed-narrow", harness.DeriveCeiling(&harness.AgentDefinition{
		Type: "lean-worker", Restricted: true, Closure: harness.ClosedAllowlist,
		Tools: []string{"Read", "Grep", "Glob"}, Source: harness.SourceProject, SourcePath: ".claude/agents/lean-worker.md",
	}))
	count("harness/builtin", harness.DeriveCeiling(&harness.AgentDefinition{
		Type: "general-purpose", Restricted: false, Closure: harness.ClosedAllowlist, Source: harness.SourceBuiltin,
	}))
	count("harness/open-denylist", harness.DeriveCeiling(&harness.AgentDefinition{
		Type: "claude", Restricted: true, Closure: harness.OpenDenylist,
		Denied: []string{"Bash", "Write", "Edit", "NotebookEdit", "WebSearch", "WebFetch"},
	}))

	t.Logf("honor_reason tally across %d cells: %+v", total, tally)

	if tally[fence.ReasonStructural] != 0 {
		t.Errorf("ReasonStructural = %d, want 0 — no lever of ANY kind is a claim this tree does not make today", tally[fence.ReasonStructural])
	}
	if tally[fence.ReasonUnderived] != 0 {
		t.Errorf("ReasonUnderived = %d, want 0 since sample0059 dropped git-remote — a future member arrives with a recorded decision, not a hunch", tally[fence.ReasonUnderived])
	}
	if total == 0 {
		t.Fatal("tally is empty — this oracle asserts a real count, not a vacuous absence of honor cells")
	}
}
