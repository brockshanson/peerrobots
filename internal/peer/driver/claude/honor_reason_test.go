package claude

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestClaudeFence_HonorReasonsPairCleanly(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "plan9"} {
		t.Run(platform, func(t *testing.T) {
			d := New(Config{Platform: platform})
			granted, err := d.Fence(fence.MinimalRequest())
			if err != nil {
				t.Fatalf("Fence returned error: %v", err)
			}
			if findings := fence.CheckHonorReasons(granted); len(findings) != 0 {
				parts := make([]string, len(findings))
				for i, f := range findings {
					parts[i] = f.Error()
				}
				t.Fatalf("platform %q: honor_reason findings: %v", platform, parts)
			}
			if findings := fence.CheckSubClaims(granted); len(findings) != 0 {
				t.Fatalf("platform %q: sub-claim findings: %v", platform, findings)
			}
		})
	}
}

func TestSecretsProfile_HonorReasonsPairCleanly(t *testing.T) {
	d := New(Config{})
	verifiedProfile := d.secretsProfile()
	if findings := fence.CheckHonorReasons(map[fence.Slat]fence.SlatProfile{fence.SlatSecrets: verifiedProfile}); len(findings) != 0 {
		t.Fatalf("verified secretsProfile: honor_reason findings: %v", findings)
	}
	if verifiedProfile.Enforcement == fence.Honor && verifiedProfile.HonorReason != fence.ReasonUnmeasured {
		t.Errorf("verified-path secretsProfile HonorReason = %q, want %q", verifiedProfile.HonorReason, fence.ReasonUnmeasured)
	}
}

func TestClaudeCeiling_HonorReasonClasses(t *testing.T) {
	darwin := New(Config{Platform: "darwin"})
	granted, err := darwin.Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}
	if got := granted[fence.SlatFS]; got.Enforcement != fence.Enforced || got.HonorReason != "" {
		t.Errorf("darwin fs = enforcement=%q reason=%q, want enforced with no HonorReason", got.Enforcement, got.HonorReason)
	}
	if got := granted[fence.SlatLedger]; got.Enforcement != fence.Enforced || got.HonorReason != "" {
		t.Errorf("ledger = enforcement=%q reason=%q, want enforced with no HonorReason", got.Enforcement, got.HonorReason)
	}
	if got := granted[fence.SlatServices]; got.Enforcement != fence.Enforced || got.HonorReason != "" {
		t.Errorf("services = enforcement=%q reason=%q, want enforced with no HonorReason", got.Enforcement, got.HonorReason)
	}
	if got := granted[fence.SlatNet]; got.Enforcement == fence.Honor {
		t.Errorf("darwin net = %+v, want enforced (both halves measured enforced)", got)
	}

	offDarwin := New(Config{Platform: "plan9"})
	grantedOff, err := offDarwin.Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}
	if got := grantedOff[fence.SlatNet].HonorReason; got != fence.ReasonUnset {
		t.Errorf("off-darwin net HonorReason = %q, want %q (roll-up of the unset local half)", got, fence.ReasonUnset)
	}
	for _, sub := range grantedOff[fence.SlatNet].SubClaims {
		if sub.Name == fence.SubNetLocal && sub.HonorReason != fence.ReasonUnset {
			t.Errorf("off-darwin net-local HonorReason = %q, want %q", sub.HonorReason, fence.ReasonUnset)
		}
		if sub.Name == fence.SubNetMediated && sub.HonorReason != "" {
			t.Errorf("off-darwin net-mediated HonorReason = %q, want empty (enforced everywhere)", sub.HonorReason)
		}
	}
}
