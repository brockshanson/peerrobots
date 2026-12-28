package gemini

import (
	"errors"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

var hostAgyPin = agyPinFor("")

func TestDeriveGeminiCeiling_WindowsClaimsOnlyConfirmedSlats(t *testing.T) {
	openSavedVariables(t)
	for _, ww := range []bool{false, true} {
		ceil := deriveGeminiCeiling(agyVersionMeasuredWindows, fenceVerdict{Verified: true}, ww, "windows")
		for _, slat := range fence.AllSlats {
			claim, confirmed := windowsGeminiConfirmed[slat]
			if claim.hireOnly && !ww {
				confirmed = false
			}
			want := fence.Enforced
			if claim.enforcement != "" {
				want = claim.enforcement
			}
			got := ceil[slat]
			if slat == fence.SlatSecrets && ww {
				if got.Enforcement != fence.Honor || !strings.Contains(got.Summary, "setx") {
					t.Fatalf("a Windows seat with a shell claims secrets: %+v", got)
				}
				continue
			}
			switch {
			case confirmed && got.Enforcement != want:
				t.Fatalf("ww=%v %s: confirmed on Windows but reads %q", ww, slat, got.Enforcement)
			case !confirmed && got.Enforcement != fence.Honor:
				t.Fatalf("ww=%v %s: no Windows cell backs it, but reads %q", ww, slat, got.Enforcement)
			case !confirmed && !strings.Contains(detailText(got), "no Windows cell"):
				t.Fatalf("ww=%v %s: honor Detail must say no Windows cell backs it, got %q", ww, slat, detailText(got))
			}
		}
		if errs := fence.CheckSubClaims(map[fence.Slat]fence.SlatProfile(ceil)); len(errs) != 0 {
			t.Fatalf("ww=%v: %v", ww, errs)
		}
		for _, v := range []string{bumpPatchForTest(agyVersionMeasuredWindows), "1.3.3", ""} {
			c := deriveGeminiCeiling(v, fenceVerdict{Verified: true}, ww, "windows")
			for _, slat := range fence.AllSlats {
				if c[slat].Enforcement != fence.Honor {
					t.Fatalf("ww=%v agy %q on windows: %s reads %q, want honor (only the Windows pin is measured)", ww, v, slat, c[slat].Enforcement)
				}
			}
		}
		c := deriveGeminiCeiling(agyVersionMeasuredWindows, fenceVerdict{Reason: "synthetic"}, ww, "windows")
		if c[fence.SlatSecrets].Enforcement != fence.Honor {
			t.Fatal("a failed spawn-time verification must still collapse the Windows ceiling")
		}
	}
	if agyPinFor("windows") != agyVersionMeasuredWindows || agyPinFor("darwin") != agyVersionMeasured {
		t.Fatal("agyPinFor must map each platform to its own pin")
	}
}

func TestGeminiWindowsServicesSummaryNamesNamedPipe(t *testing.T) {
	ceil := deriveGeminiCeiling(agyVersionMeasuredWindows, fenceVerdict{Verified: true}, true, "windows")
	s := ceil[fence.SlatServices]
	if s.Summary == geminiServicesText.summary {
		t.Fatalf("Windows services summary still uses darwin/shared text: %q", s.Summary)
	}
	for _, want := range []string{"Windows", "named pipe", "AF_UNIX"} {
		if !strings.Contains(s.Summary, want) {
			t.Errorf("Windows services summary missing %q: %q", want, s.Summary)
		}
	}
	if errs := fence.CheckProfileText(fence.SlatServices, s); len(errs) != 0 {
		t.Fatalf("Windows services profile text invalid: %v", errs)
	}
}

func withDistinctAgyPins(t *testing.T) {
	t.Helper()
	saved := agyPinByPlatform
	t.Cleanup(func() { agyPinByPlatform = saved })
	agyPinByPlatform = map[string]string{"windows": "9.1.0", "linux": "9.2.0"}
}

func TestAgyPinForReadsTheArgumentPlatformsOwnPin(t *testing.T) {
	withDistinctAgyPins(t)
	for platform, want := range map[string]string{"windows": "9.1.0", "linux": "9.2.0", "darwin": agyVersionMeasured} {
		if got := agyPinFor(platform); got != want {
			t.Errorf("agyPinFor(%s) = %s, want %s", platform, got, want)
		}
	}
}

func openSavedVariables(t *testing.T) {
	t.Helper()
	old := procwall.CheckSaved
	t.Cleanup(func() { procwall.CheckSaved = old })
	procwall.CheckSaved = func() error { return errors.New("saved variables are open") }
}
