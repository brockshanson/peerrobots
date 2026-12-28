package harness

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func checkHonorReasonsClean(t *testing.T, name string, ceil fence.Ceiling) {
	t.Helper()
	if findings := fence.CheckHonorReasons(ceil); len(findings) != 0 {
		parts := make([]string, len(findings))
		for i, f := range findings {
			parts[i] = f.Error()
		}
		t.Errorf("%s: honor_reason findings: %v", name, parts)
	}
	if findings := fence.CheckSubClaims(ceil); len(findings) != 0 {
		t.Errorf("%s: sub-claim findings: %v", name, findings)
	}
}

func TestHarnessCeiling_HonorReasonsPairCleanly(t *testing.T) {
	cases := map[string]fence.Ceiling{
		"unrestricted (no tools: allowlist)": DeriveCeiling(&AgentDefinition{
			Type: "critic", Restricted: false, Closure: ClosedAllowlist,
		}),
		"closed allowlist, project-sourced, narrow": DeriveCeiling(&AgentDefinition{
			Type: "lean-worker", Restricted: true, Closure: ClosedAllowlist,
			Tools: []string{"Read", "Grep", "Glob"}, Source: SourceProject, SourcePath: ".claude/agents/lean-worker.md",
		}),
		"closed allowlist, project-sourced, has Bash/Write": DeriveCeiling(&AgentDefinition{
			Type: "general", Restricted: true, Closure: ClosedAllowlist,
			Tools: []string{"Read", "Write", "Bash"}, Source: SourceProject, SourcePath: ".claude/agents/general.md",
		}),
		"closed allowlist, SourceBuiltin (documentation-derived, downgraded)": DeriveCeiling(&AgentDefinition{
			Type: "general-purpose", Restricted: false, Closure: ClosedAllowlist, Source: SourceBuiltin,
		}),
		"open denylist (claude shape, downgraded)": DeriveCeiling(&AgentDefinition{
			Type: "claude", Restricted: true, Closure: OpenDenylist,
			Denied: []string{"Bash", "Write", "Edit", "NotebookEdit", "WebSearch", "WebFetch"},
		}),
		"Workflow boundary: no agent() calls at all": workflowHonorCeiling("no agent() calls"),
		"Workflow boundary: forced honor over an otherwise-enforced interior ceiling": forceWorkflowHonor(DeriveCeiling(&AgentDefinition{
			Type: "lean-worker", Restricted: true, Closure: ClosedAllowlist,
			Tools: []string{"Read", "Grep", "Glob"}, Source: SourceProject, SourcePath: ".claude/agents/lean-worker.md",
		})),
	}
	for name, ceil := range cases {
		t.Run(name, func(t *testing.T) {
			checkHonorReasonsClean(t, name, ceil)
		})
	}
}

func TestHarnessCeiling_HonorReasonClasses(t *testing.T) {
	unrestricted := DeriveCeiling(&AgentDefinition{Type: "critic", Restricted: false, Closure: ClosedAllowlist})
	for _, slat := range fence.AllSlats {
		if got := unrestricted[slat].HonorReason; got != fence.ReasonUnbuilt {
			t.Errorf("unrestricted %s HonorReason = %q, want %q", slat, got, fence.ReasonUnbuilt)
		}
	}

	builtin := DeriveCeiling(&AgentDefinition{Type: "general-purpose", Restricted: false, Closure: ClosedAllowlist, Source: SourceBuiltin})
	for _, slat := range fence.AllSlats {
		if got := builtin[slat].HonorReason; got != fence.ReasonUnbuilt {
			t.Errorf("SourceBuiltin %s HonorReason = %q, want %q", slat, got, fence.ReasonUnbuilt)
		}
	}

	open := DeriveCeiling(&AgentDefinition{
		Type: "claude", Restricted: true, Closure: OpenDenylist,
		Denied: []string{"Bash", "Write", "Edit", "NotebookEdit", "WebSearch", "WebFetch"},
	})
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatServices, fence.SlatNet, fence.SlatLedger} {
		if got := open[slat].HonorReason; got != fence.ReasonUnbuilt {
			t.Errorf("open-denylist %s HonorReason = %q, want %q", slat, got, fence.ReasonUnbuilt)
		}
	}

	narrow := DeriveCeiling(&AgentDefinition{
		Type: "lean-worker", Restricted: true, Closure: ClosedAllowlist,
		Tools: []string{"Read", "Grep", "Glob"}, Source: SourceProject, SourcePath: ".claude/agents/lean-worker.md",
	})
	if got := narrow[fence.SlatSecrets].HonorReason; got != fence.ReasonUnbuilt {
		t.Errorf("secrets HonorReason = %q, want %q (not underived, pending a decision)", got, fence.ReasonUnbuilt)
	}

	forced := forceWorkflowHonor(narrow)
	for _, slat := range fence.AllSlats {
		if got := forced[slat].HonorReason; got != fence.ReasonUnbuilt {
			t.Errorf("Workflow-forced %s HonorReason = %q, want %q", slat, got, fence.ReasonUnbuilt)
		}
	}
}
