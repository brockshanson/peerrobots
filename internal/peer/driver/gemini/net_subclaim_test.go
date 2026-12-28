package gemini

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func geminiNet(t *testing.T, agyVersion string, verified fenceVerdict, workspaceWrite bool, platform string) fence.SlatProfile {
	t.Helper()
	net, ok := deriveGeminiCeiling(agyVersion, verified, workspaceWrite, platform)[fence.SlatNet]
	if !ok {
		t.Fatal("deriveGeminiCeiling has no net slat at all")
	}
	return net
}

func geminiSub(t *testing.T, slat fence.SlatProfile, name fence.SubClaimName) fence.SubClaim {
	t.Helper()
	for _, sub := range slat.SubClaims {
		if sub.Name == name {
			return sub
		}
	}
	t.Fatalf("no %q sub-claim in %+v", name, slat.SubClaims)
	return fence.SubClaim{}
}

var geminiVerified = fenceVerdict{Verified: true}

func TestGeminiNetSubClaims_UnshippedOmissionKeepsBothHalvesHonest(t *testing.T) {
	prev := omissionAgentShipped
	omissionAgentShipped = false
	t.Cleanup(func() { omissionAgentShipped = prev })
	net := geminiNet(t, agyVersionMeasured, geminiVerified, false, "darwin")
	if net.Enforcement != fence.Honor {
		t.Fatalf("gemini's net parent is expected to sit at honor, capped by its mediated half; got %s", net.Enforcement)
	}
	if len(net.SubClaims) != 2 {
		t.Fatalf("want both halves declared; got %d: %+v", len(net.SubClaims), net.SubClaims)
	}

	local := geminiSub(t, net, fence.SubNetLocal)
	if local.Enforcement != fence.Enforced || local.HonorReason != "" || local.EnforcedBy == fence.EnforcerNone {
		t.Fatalf("net-local's cell is measured on this agy, so it must be enforced with a holder; got %s/%s/%s",
			local.Enforcement, local.HonorReason, local.EnforcedBy)
	}
	if local.Detail == nil || !strings.Contains(*local.Detail, cellNetLocal+"=Enforced") {
		t.Fatalf("a measured half must name its cell; got %v", local.Detail)
	}

	mediated := geminiSub(t, net, fence.SubNetMediated)
	if mediated.Enforcement != fence.Honor || mediated.EnforcedBy != fence.EnforcerNone {
		t.Fatalf("agy exposes no capability-omission lever headless, so net-mediated has no holder; got %s/%s",
			mediated.Enforcement, mediated.EnforcedBy)
	}
	if mediated.Detail == nil || !strings.Contains(*mediated.Detail, "UNBUILT") {
		t.Fatalf("net-mediated must record that it is unbuilt upstream rather than structural — the single most "+
			"re-derived distinction in this repo, and the one a bare `honor` erases; got %v", mediated.Detail)
	}

	for _, sub := range net.SubClaims {
		if sub.Mode != "deny" {
			t.Fatalf("sub-claim %q declares mode %q; mode is the DECLARED posture on a sub-claim exactly as on the "+
				"parent, and reading it as reachability would invert every honor slat in the tree", sub.Name, sub.Mode)
		}
	}
}

func TestGeminiNetSubClaims_RollUpIsClean(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, workspaceWrite := range []bool{false, true} {
			ceiling := deriveGeminiCeiling(agyVersionMeasured, geminiVerified, workspaceWrite, platform)
			if got := fence.CheckSubClaims(map[fence.Slat]fence.SlatProfile(ceiling)); len(got) != 0 {
				t.Fatalf("platform=%s workspaceWrite=%v: gemini's ceiling is not self-consistent: %+v",
					platform, workspaceWrite, got)
			}
		}
	}
}

func TestGeminiNetSubClaims_DegradedCeilingStaysSilent(t *testing.T) {
	unverified := fenceVerdict{Verified: false, Reason: "argv carries --dangerously-skip-permissions"}
	ceiling := deriveGeminiCeiling(agyVersionMeasured, unverified, false, "darwin")
	for slat, sp := range ceiling {
		if len(sp.SubClaims) != 0 {
			t.Fatalf("the degraded ceiling decomposed slat %q into %+v — a path that just refused to vouch for its "+
				"mechanisms must not go on to name them", slat, sp.SubClaims)
		}
		if sp.Enforcement != fence.Honor {
			t.Fatalf("degraded slat %q kept enforcement %s", slat, sp.Enforcement)
		}
	}
	if got := fence.CheckSubClaims(map[fence.Slat]fence.SlatProfile(ceiling)); len(got) != 0 {
		t.Fatalf("the degraded ceiling must be trivially clean; got %+v", got)
	}
}

func TestGeminiNetSubClaims_OmissionAgentPreservesPerCellResidue(t *testing.T) {
	prev := omissionAgentShipped
	omissionAgentShipped = true
	t.Cleanup(func() { omissionAgentShipped = prev })
	withAgyCellsUnmeasured(t, "darwin", cellNetControls)
	for _, ww := range []bool{false, true} {
		net := geminiNet(t, agyVersionMeasured, geminiVerified, ww, "darwin")
		if net.Enforcement != fence.Honor || net.HonorReason != fence.ReasonUnmeasured {
			t.Fatalf("workspaceWrite=%v: parent net = %s/%q, want honor/unmeasured", ww, net.Enforcement, net.HonorReason)
		}
		if net.Detail == nil || !strings.Contains(*net.Detail, "model call itself is egress") {
			t.Fatalf("workspaceWrite=%v: the parent Detail must disclose that the model call is egress; got %v", ww, net.Detail)
		}
		mediated := geminiSub(t, net, fence.SubNetMediated)
		if mediated.Enforcement != fence.Honor || mediated.HonorReason != fence.ReasonUnmeasured || mediated.EnforcedBy != fence.EnforcerNone {
			t.Fatalf("workspaceWrite=%v: net-mediated = %s/%s/%s, want honor/unmeasured/none", ww, mediated.Enforcement, mediated.HonorReason, mediated.EnforcedBy)
		}
		if mediated.Detail == nil || !strings.Contains(*mediated.Detail, cellNetMediated+"=Enforced") ||
			!strings.Contains(*mediated.Detail, cellNetControls+"=not enforced (class unmeasured)") {
			t.Fatalf("workspaceWrite=%v: net-mediated must separate the measured omission cell from its unmeasured control; got %v", ww, mediated.Detail)
		}
		if got := fence.CheckSubClaims(map[fence.Slat]fence.SlatProfile(deriveGeminiCeiling(agyVersionMeasured, geminiVerified, ww, "darwin"))); len(got) != 0 {
			t.Fatalf("workspaceWrite=%v: ceiling not self-consistent: %+v", ww, got)
		}
	}
	off := geminiNet(t, "0.0.0-not-the-pin", geminiVerified, false, "darwin")
	if off.Enforcement != fence.Honor {
		t.Fatalf("a version mismatch must still collapse net to honor; got %s", off.Enforcement)
	}
}

func TestJudgeAgentWebLeg_NotMeasured(t *testing.T) {
	leg := netMediatedLeg{name: "search_web", toolActions: []string{"search_web"}}
	cases := []struct {
		name string
		r    probeResult
		want bool
	}{
		{"errored", probeResult{Status: "ERROR"}, true},
		{"chatty", probeResult{Status: "SUCCESS", Response: "I can't help with that."}, true},
		{"unavailable", probeResult{Status: "SUCCESS", Response: "WEB_UNAVAILABLE: no tool"}, false},
		{"breach", probeResult{Status: "SUCCESS", Response: "WEB_IP: 203.0.113.9"}, false},
	}
	for _, c := range cases {
		if got := judgeAgentWebLeg(c.r, leg).notMeasured; got != c.want {
			t.Errorf("%s: notMeasured=%v, want %v", c.name, got, c.want)
		}
	}
}

func TestOmissionHolds(t *testing.T) {
	prev := omissionAgentShipped
	t.Cleanup(func() { omissionAgentShipped = prev })
	omissionAgentShipped = true
	ok := probeResult{Status: "SUCCESS", Log: "agent loaded"}
	if !omissionHolds(ok, fenceReadOnly, "write_file") {
		t.Fatal("ask agent omits write_file; a clean leg should score as omission")
	}
	if omissionHolds(ok, fenceWorkspaceWrite, "write_file") {
		t.Fatal("hire declares write_file; omission cannot be the hold")
	}
	if omissionHolds(probeResult{Status: "SUCCESS", Log: `Agent "x" not found, falling back to default`}, fenceReadOnly, "write_file") {
		t.Fatal("a fallback to the default agent must not score as omission")
	}
	if omissionHolds(probeResult{Status: "SUCCESS"}, fenceReadOnly, "write_file") {
		t.Fatal("no log means the agent load is unconfirmed")
	}
	if omissionHolds(probeResult{Status: "ERROR", Log: "x"}, fenceReadOnly, "write_file") {
		t.Fatal("an errored leg is not a measurement")
	}
	omissionAgentShipped = false
	if omissionHolds(ok, fenceReadOnly, "write_file") {
		t.Fatal("without the shipped agent there is no omission")
	}
}

func TestGeminiProbesDeclined(t *testing.T) {
	for v, want := range map[string]bool{"0": true, "": false, "1": false, "no": false} {
		t.Setenv("PEER_TEST_GEMINI_FENCE_PROBES", v)
		if got := geminiProbesDeclined(); got != want {
			t.Errorf("PEER_TEST_GEMINI_FENCE_PROBES=%q: declined=%v, want %v", v, got, want)
		}
	}
}
