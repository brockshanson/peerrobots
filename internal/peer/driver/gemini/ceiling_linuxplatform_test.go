package gemini

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func withEveryLinuxCellMeasured(t *testing.T) {
	t.Helper()
	saved := map[agyCellPlatformMeasurement]string{}
	for k, v := range agyFenceCellMeasuredVersion {
		saved[k] = v
	}
	t.Cleanup(func() { agyFenceCellMeasuredVersion = saved })
	next := map[agyCellPlatformMeasurement]string{}
	for k, v := range saved {
		next[k] = v
	}
	for cell := range agyFenceCellPlatforms {
		next[agyCellPlatformMeasurement{cell, "linux"}] = agyPinFor("linux")
	}
	agyFenceCellMeasuredVersion = next
}

func withAgyCellsUnmeasured(t *testing.T, platform string, cells ...string) {
	t.Helper()
	saved := agyFenceCellMeasuredVersion
	t.Cleanup(func() { agyFenceCellMeasuredVersion = saved })
	next := map[agyCellPlatformMeasurement]string{}
	for k, v := range saved {
		next[k] = v
	}
	for _, cell := range cells {
		delete(next, agyCellPlatformMeasurement{cell, platform})
	}
	agyFenceCellMeasuredVersion = next
}

func withAgyCellsMeasured(t *testing.T, platform string, cells ...string) {
	t.Helper()
	saved := agyFenceCellMeasuredVersion
	t.Cleanup(func() { agyFenceCellMeasuredVersion = saved })
	next := map[agyCellPlatformMeasurement]string{}
	for k, v := range saved {
		next[k] = v
	}
	for _, cell := range cells {
		next[agyCellPlatformMeasurement{cell, platform}] = agyPinFor(platform)
	}
	agyFenceCellMeasuredVersion = next
}

func TestLinuxCeiling_ReadsHonorUntilLinuxCellsAreMeasured(t *testing.T) {
	all := make([]string, 0, len(agyFenceCellPlatforms))
	for cell := range agyFenceCellPlatforms {
		all = append(all, cell)
	}
	withAgyCellsUnmeasured(t, "linux", all...)
	linuxPin := agyPinFor("linux")
	if g := collapseGate(linuxPin, fenceVerdict{Verified: true}, "linux"); g != GateNone {
		t.Fatalf("Linux is a claimed platform, so the platform gate must not collapse it: %q", g)
	}
	for _, ww := range []bool{true, false} {
		for slat, p := range deriveGeminiCeiling(linuxPin, fenceVerdict{Verified: true}, ww, "linux") {
			if p.Enforcement != fence.Honor || p.HonorReason != fence.ReasonUnmeasured {
				t.Errorf("workspaceWrite=%v %s: no Linux cell at agy %s, want honor/unmeasured, got %s/%s",
					ww, slat, linuxPin, p.Enforcement, p.HonorReason)
			}
		}
	}
}

func TestLinuxCeiling_MeasuredCellsClaimWithLinuxWords(t *testing.T) {
	withEveryLinuxCellMeasured(t)
	withLinuxWall(t, nil)
	linuxPin := agyPinFor("linux")
	for _, ww := range []bool{true, false} {
		for slat, p := range deriveGeminiCeiling(linuxPin, fenceVerdict{Verified: true}, ww, "linux") {
			if p.Enforcement == fence.Honor {
				t.Errorf("workspaceWrite=%v %s: every Linux cell measured, still honor: %s", ww, slat, p.Summary)
			}
			texts := []string{p.Summary, p.How}
			for _, s := range p.SubClaims {
				texts = append(texts, s.Summary, s.How)
			}
			for _, s := range texts {
				if strings.Contains(s, "Seatbelt") || strings.Contains(s, "measured on macOS") {
					t.Errorf("workspaceWrite=%v %s: Linux text names the macOS mechanism: %s", ww, slat, s)
				}
			}
		}
	}
}

func TestLinuxCeiling_UnsupportedPlatformStillCollapses(t *testing.T) {
	if g := collapseGate(agyVersionMeasured, fenceVerdict{Verified: true}, "freebsd"); g != GatePlatform {
		t.Fatalf("an unmeasured OS must collapse at the platform gate, got %q", g)
	}
}
