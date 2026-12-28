package claude

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/docmatrix"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestWindowsDocRowMatchesFence(t *testing.T) {
	row, err := docmatrix.WindowsRow("claude")
	if err != nil {
		t.Fatal(err)
	}
	granted, err := New(Config{Platform: "windows", VersionProbe: func() string { return claudeVersionMeasuredWindows }}).Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatal(err)
	}
	for _, slat := range docmatrix.Slats {
		if got, doc := string(granted[fence.Slat(slat)].Enforcement), row[slat]; got != doc {
			t.Errorf("claude %s on windows: Fence() says %q, docs/windows/support.md says %q", slat, got, doc)
		}
	}
}
