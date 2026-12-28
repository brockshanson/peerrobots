package gemini

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/authloc"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestCarriedForwardVersionStillClaimsNoEnforcement(t *testing.T) {
	carried, ok := authloc.FindForVersion(authloc.SeatGemini, authloc.PlatformDarwin, "1.6.9")
	if !ok || carried.Evidence != authloc.CarriedForward {
		t.Fatalf("precondition: 1.6.9 must read as carried forward, got %+v ok=%v", carried, ok)
	}
	drift := CheckAgyVersionFor("1.6.9", "darwin")
	if !drift.Drifted {
		t.Fatal("a version past the pin must read as drifted, or nothing downgrades the claims")
	}
	for slat, profile := range deriveGeminiCeiling("1.6.9", fenceVerdict{Verified: true}, true, "darwin") {
		if profile.Enforcement == fence.Enforced {
			t.Errorf("limit %q claims enforcement on an unmeasured version: staging a credential must never imply a measured fence", slat)
		}
	}
	if msg := drift.DriftMessage(); !strings.Contains(msg, "1.6.9") || !strings.Contains(msg, agyVersionMeasured) {
		t.Errorf("the drift message must name both versions: %s", msg)
	}
}

// The two gates are independent by construction: one decides whether peer will
// stage a login, the other whether the limits count as enforced. This ties them
// so an edit to either side fails here rather than in the field.
func TestEveryVersionPeerWillSignInOnEitherIsMeasuredOrClaimsNothing(t *testing.T) {
	measuredSeen, carriedSeen := 0, 0
	for _, v := range []string{agyVersionMeasured, "1.6.9", "2.0.0"} {
		row, ok := authloc.FindForVersion(authloc.SeatGemini, authloc.PlatformDarwin, v)
		if !ok || row.Evidence == authloc.Unmeasured {
			continue // peer refuses to sign in here, so it claims nothing
		}
		if row.Evidence == authloc.CarriedForward {
			carriedSeen++
		} else {
			measuredSeen++
		}
		measured := v == agyVersionMeasured
		enforced := false
		for _, profile := range deriveGeminiCeiling(v, fenceVerdict{Verified: true}, true, "darwin") {
			if profile.Enforcement == fence.Enforced {
				enforced = true
			}
		}
		if !measured && enforced {
			t.Errorf("agy %s: peer stages a login through %s evidence yet a limit still reads enforced", v, row.Evidence)
		}
		if measured && !enforced {
			t.Errorf("agy %s is the measured version and peer signs in on it, yet no limit reads enforced: the positive control is gone", v)
		}
	}
	if measuredSeen == 0 || carriedSeen == 0 {
		t.Fatalf("measured=%d carried=%d: this test asserts nothing unless it reached both a measured version and a carried one", measuredSeen, carriedSeen)
	}
}
