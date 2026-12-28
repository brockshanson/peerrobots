package codex

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

var codexHonorReasonCases = []struct {
	name           string
	platform       string
	workspaceWrite bool
	env            envVerdict
}{
	{"darwin ask", "darwin", false, okEnv()},
	{"darwin hire", "darwin", true, okEnv()},
	{"linux ask (confirmed slats)", "linux", false, okEnv()},
	{"linux hire (confirmed slats)", "linux", true, okEnv()},
	{"unmeasured platform ask", "windows", false, okEnv()},
	{"unmeasured platform hire", "windows", true, okEnv()},
	{"darwin ask, secrets rehearsal failed", "darwin", false, envVerdict{Reason: "synthetic rehearsal failure for this test"}},
	{"darwin hire, secrets rehearsal failed", "darwin", true, envVerdict{Reason: "synthetic rehearsal failure for this test"}},
}

func TestCodexCeiling_HonorReasonsPairCleanly(t *testing.T) {
	for _, c := range codexHonorReasonCases {
		t.Run(c.name, func(t *testing.T) {
			ceil := deriveCodexCeiling(c.platform, c.workspaceWrite, c.env)
			if findings := fence.CheckHonorReasons(ceil); len(findings) != 0 {
				parts := make([]string, len(findings))
				for i, f := range findings {
					parts[i] = f.Error()
				}
				t.Fatalf("deriveCodexCeiling(%q, %v) has honor_reason findings: %v", c.platform, c.workspaceWrite, parts)
			}
			if findings := fence.CheckSubClaims(ceil); len(findings) != 0 {
				t.Fatalf("deriveCodexCeiling(%q, %v) has sub-claim findings: %v", c.platform, c.workspaceWrite, findings)
			}
		})
	}
}

func TestCodexCeiling_HonorReasonClasses(t *testing.T) {
	darwin := deriveCodexCeiling("darwin", false, okEnv())
	if got := darwin[fence.SlatNet].HonorReason; got != "" {
		t.Errorf("darwin net HonorReason = %q, want empty (enforced: both halves enforced)", got)
	}
	for _, sub := range darwin[fence.SlatNet].SubClaims {
		if sub.Name == fence.SubNetMediated && sub.HonorReason != "" {
			t.Errorf("darwin net-mediated HonorReason = %q, want empty (enforced by capability omission)", sub.HonorReason)
		}
		if sub.Name == fence.SubNetLocal && sub.HonorReason != "" {
			t.Errorf("darwin net-local HonorReason = %q, want empty (enforced on the measured platform)", sub.HonorReason)
		}
	}

	other := deriveCodexCeiling("plan9", false, okEnv())
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatLedger, fence.SlatServices} {
		if got := other[slat].HonorReason; got != fence.ReasonUnmeasured {
			t.Errorf("unmeasured-platform %s HonorReason = %q, want %q", slat, got, fence.ReasonUnmeasured)
		}
	}
	for _, sub := range other[fence.SlatNet].SubClaims {
		if sub.Name == fence.SubNetLocal && sub.HonorReason != fence.ReasonUnmeasured {
			t.Errorf("unmeasured-platform net-local HonorReason = %q, want %q", sub.HonorReason, fence.ReasonUnmeasured)
		}
	}
	if got := other[fence.SlatNet].HonorReason; got != fence.ReasonUnmeasured {
		t.Errorf("unmeasured-platform net HonorReason = %q, want %q (only the local half is honor there)", got, fence.ReasonUnmeasured)
	}

	failing := deriveCodexCeiling("darwin", false, envVerdict{Reason: "synthetic"})
	if got := failing[fence.SlatSecrets].HonorReason; got != fence.ReasonUnmeasured {
		t.Errorf("secrets rehearsal-fail HonorReason = %q, want %q", got, fence.ReasonUnmeasured)
	}
}

func TestCodexCeiling_HonorReasonTally(t *testing.T) {
	tally := map[fence.HonorReason]int{}
	total := 0
	for _, c := range codexHonorReasonCases {
		ceil := deriveCodexCeiling(c.platform, c.workspaceWrite, c.env)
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
	t.Logf("codex honor_reason tally across %d cells: %+v", total, tally)
	if tally[fence.ReasonStructural] != 0 {
		t.Errorf("ReasonStructural = %d, want 0 — no lever of ANY kind is a claim codex does not make today", tally[fence.ReasonStructural])
	}
	if tally[fence.ReasonUnderived] != 0 {
		t.Errorf("ReasonUnderived = %d, want 0 — codex decomposes no slat whose halves would be underived", tally[fence.ReasonUnderived])
	}
	if total == 0 {
		t.Fatal("tally is empty — this oracle asserts a real count, not a vacuous absence of honor cells")
	}
}
