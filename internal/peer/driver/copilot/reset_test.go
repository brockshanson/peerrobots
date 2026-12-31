package copilot

import (
	"fmt"
	"testing"
)

func TestResetLimitsPutsBackANewDriver(t *testing.T) {
	d := New(Config{WorkspaceWrite: true, Platform: "darwin"})
	was := fmt.Sprintf("%+v", d)
	d.LimitReads()
	d.opensProject = true
	_ = d.OpenSites([]string{"go.dev"})
	if fmt.Sprintf("%+v", d) == was {
		t.Fatal("the control failed: nothing was turned on")
	}
	d.ResetLimits()
	if now := fmt.Sprintf("%+v", d); now != was {
		t.Errorf("after a reset:\n%s\nwant\n%s", now, was)
	}
}
