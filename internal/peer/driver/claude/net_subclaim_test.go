package claude

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func claudeNet(t *testing.T) fence.SlatProfile {
	t.Helper()
	profile, err := (&Driver{}).Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}
	net, ok := profile[fence.SlatNet]
	if !ok {
		t.Fatal("no net slat in the claude profile")
	}
	return net
}

func claudeSub(t *testing.T, slat fence.SlatProfile, name fence.SubClaimName) fence.SubClaim {
	t.Helper()
	for _, sub := range slat.SubClaims {
		if sub.Name == name {
			return sub
		}
	}
	t.Fatalf("no %q sub-claim in %+v", name, slat.SubClaims)
	return fence.SubClaim{}
}

func TestClaudeNetSubClaims_TheInversion(t *testing.T) {
	net := claudeNet(t)
	if len(net.SubClaims) != 2 {
		t.Fatalf("want both halves declared; got %d: %+v", len(net.SubClaims), net.SubClaims)
	}

	local := claudeSub(t, net, fence.SubNetLocal)
	if local.Enforcement != fence.Honor || local.EnforcedBy != fence.EnforcerNone {
		t.Fatalf("this driver wires no sandbox and no network policy — --disallowedTools is an open denylist and "+
			"Monitor/Skill/ToolSearch survive it carrying shell — so net-local has no holder TODAY; got %s/%s. "+
			"If you are raising this because a lever was wired, sample0060 owns the measurement that must "+
			"precede the upgrade", local.Enforcement, local.EnforcedBy)
	}

	mediated := claudeSub(t, net, fence.SubNetMediated)
	if mediated.Enforcement != fence.Enforced {
		t.Fatalf("WebSearch and WebFetch are named in --disallowedTools and the subprocess's own system/init record "+
			"reports them physically absent from its roster; net-mediated is enforced, got %s", mediated.Enforcement)
	}
	if mediated.EnforcedBy != fence.EnforcerPeer {
		t.Fatalf("net-mediated is enforced by %q, want %q: Anthropic exposes the lever, but it is THIS driver's argv "+
			"that pulls it and it is auditable from this repo's own source — `provider` is for mechanisms the vendor "+
			"operates and we cannot audit", mediated.EnforcedBy, fence.EnforcerPeer)
	}
	if mediated.Detail == nil || !strings.Contains(*mediated.Detail, "TestClaudeFence_Net_MediatedToolsAbsentFromRoster") {
		t.Fatalf("the only enforced net claim in the tree must name the probe that measures it; got %v", mediated.Detail)
	}
	if !strings.Contains(*mediated.Detail, "RESIDUE") {
		t.Fatalf("net-mediated is enforced by an OPEN denylist and must keep naming the residue that leaves; got %v",
			*mediated.Detail)
	}
}

func TestClaudeNetSubClaims_RollUpIsClean(t *testing.T) {
	profile, err := (&Driver{}).Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}
	if got := fence.CheckSubClaims(map[fence.Slat]fence.SlatProfile(profile)); len(got) != 0 {
		t.Fatalf("claude's profile is not self-consistent: %+v", got)
	}
	if net := profile[fence.SlatNet]; net.Enforcement != fence.Honor {
		t.Fatalf("the parent net word must sit at its weakest half (net-local, unheld); got %s", net.Enforcement)
	}
}

func TestClaudeNetSubClaims_EnforcedHalvesNameAProbe(t *testing.T) {
	profile, err := (&Driver{}).Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}
	for slat, sp := range profile {
		for _, sub := range sp.SubClaims {
			if sub.Enforcement != fence.Enforced {
				continue
			}
			if sub.Detail == nil || !strings.Contains(*sub.Detail, "probe-verified: Test") {
				t.Fatalf("slat %q half %q claims enforced with no named probe: %v", slat, sub.Name, sub.Detail)
			}
		}
	}
}
