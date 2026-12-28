package gemini

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

var geminiHonorReasonCases = []struct {
	name           string
	agyVersion     string
	verified       fenceVerdict
	workspaceWrite bool
	platform       string
}{
	{"ask, verified, measured version+platform", agyVersionMeasured, fenceVerdict{Verified: true}, false, shippedPlatform},
	{"hire, verified, measured version+platform", agyVersionMeasured, fenceVerdict{Verified: true}, true, shippedPlatform},
	{"gate collapse: not verified", agyVersionMeasured, fenceVerdict{Reason: "synthetic: fence not verified"}, false, shippedPlatform},
	{"gate collapse: platform mismatch", agyVersionMeasured, fenceVerdict{Verified: true}, false, "linux"},
	{"gate collapse: version mismatch", "9.9.9", fenceVerdict{Verified: true}, false, shippedPlatform},
	{"gate collapse: hire, version mismatch", "9.9.9", fenceVerdict{Verified: true}, true, shippedPlatform},
}

func TestGeminiCeiling_HonorReasonsPairCleanly(t *testing.T) {
	for _, c := range geminiHonorReasonCases {
		t.Run(c.name, func(t *testing.T) {
			ceil := deriveGeminiCeiling(c.agyVersion, c.verified, c.workspaceWrite, c.platform)
			if findings := fence.CheckHonorReasons(ceil); len(findings) != 0 {
				parts := make([]string, len(findings))
				for i, f := range findings {
					parts[i] = f.Error()
				}
				t.Fatalf("deriveGeminiCeiling(%q, %+v, %v, %q) has honor_reason findings: %v",
					c.agyVersion, c.verified, c.workspaceWrite, c.platform, parts)
			}
			if findings := fence.CheckSubClaims(ceil); len(findings) != 0 {
				t.Fatalf("deriveGeminiCeiling(%q, %+v, %v, %q) has sub-claim findings: %v",
					c.agyVersion, c.verified, c.workspaceWrite, c.platform, findings)
			}
		})
	}
}

func TestGeminiCeiling_HonorReasonClasses(t *testing.T) {
	verified := fenceVerdict{Verified: true}
	shipped := deriveGeminiCeiling(agyVersionMeasured, verified, false, shippedPlatform)
	if got := shipped[fence.SlatNet]; got.Enforcement != fence.Enforced || got.HonorReason != "" {
		t.Errorf("shipped net = %s/%q, want enforced with every darwin cell measured", got.Enforcement, got.HonorReason)
	}
	prev := omissionAgentShipped
	omissionAgentShipped = false
	t.Cleanup(func() { omissionAgentShipped = prev })
	normal := deriveGeminiCeiling(agyVersionMeasured, verified, false, shippedPlatform)
	if got := normal[fence.SlatNet].HonorReason; got != fence.ReasonUnbuilt {
		t.Errorf("net HonorReason = %q, want %q", got, fence.ReasonUnbuilt)
	}
	for _, sub := range normal[fence.SlatNet].SubClaims {
		if sub.Name == fence.SubNetMediated && sub.HonorReason != fence.ReasonUnbuilt {
			t.Errorf("net-mediated HonorReason = %q, want %q", sub.HonorReason, fence.ReasonUnbuilt)
		}
		if sub.Name == fence.SubNetLocal && (sub.Enforcement != fence.Enforced || sub.HonorReason != "") {
			t.Errorf("net-local = %s/%q, want enforced: its cell is measured", sub.Enforcement, sub.HonorReason)
		}
	}

	collapsed := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Reason: "synthetic"}, false, shippedPlatform)
	for _, slat := range fence.AllSlats {
		if got := collapsed[slat].HonorReason; got != fence.ReasonUnmeasured {
			t.Errorf("gate-collapse %s HonorReason = %q, want %q", slat, got, fence.ReasonUnmeasured)
		}
	}
}

func TestGeminiCeiling_HonorReasonTally(t *testing.T) {
	tally := map[fence.HonorReason]int{}
	total := 0
	for _, c := range geminiHonorReasonCases {
		ceil := deriveGeminiCeiling(c.agyVersion, c.verified, c.workspaceWrite, c.platform)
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
	t.Logf("gemini honor_reason tally across %d cells: %+v", total, tally)
	if tally[fence.ReasonStructural] != 0 {
		t.Errorf("ReasonStructural = %d, want 0 — no lever of ANY kind is a claim gemini does not make today", tally[fence.ReasonStructural])
	}
	if tally[fence.ReasonUnderived] != 0 {
		t.Errorf("ReasonUnderived = %d, want 0 — gemini decomposes no slat whose halves would be underived", tally[fence.ReasonUnderived])
	}
	if total == 0 {
		t.Fatal("tally is empty — this oracle asserts a real count, not a vacuous absence of honor cells")
	}
}
