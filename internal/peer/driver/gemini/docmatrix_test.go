package gemini

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/docmatrix"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestWindowsDocRowMatchesCeiling(t *testing.T) {
	row, err := docmatrix.WindowsRow("gemini")
	if err != nil {
		t.Fatal(err)
	}
	ceil := deriveGeminiCeiling(agyVersionMeasuredWindows, fenceVerdict{Verified: true}, true, "windows")
	for _, slat := range docmatrix.Slats {
		if got, doc := string(ceil[fence.Slat(slat)].Enforcement), row[slat]; got != doc {
			t.Errorf("gemini %s on windows: ceiling says %q, docs/windows/support.md says %q", slat, got, doc)
		}
	}
}
