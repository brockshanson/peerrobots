package codex

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/docmatrix"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestWindowsDocRowMatchesCeiling(t *testing.T) {
	row, err := docmatrix.WindowsRow("codex")
	if err != nil {
		t.Fatal(err)
	}
	ceil := deriveCodexCeilingMode("windows", true, okEnv(), windowsMeasuredMode)
	for _, slat := range docmatrix.Slats {
		if got, doc := string(ceil[fence.Slat(slat)].Enforcement), row[slat]; got != doc {
			t.Errorf("codex %s on windows (mxc): ceiling says %q, docs/windows/support.md says %q", slat, got, doc)
		}
	}
}
