package gemini

import (
	"fmt"
	"testing"
)

func TestResetLimitsPutsBackANewDriver(t *testing.T) {
	d := New(Config{WorkspaceWrite: true})
	was := fmt.Sprintf("%+v", d)
	d.LimitJobReads()
	d.jobFence, d.viewLimit, d.agyLimit = true, true, true
	d.opensProject, d.fileRule = true, "read_file(/x)"
	d.SearchWeb()
	_ = d.OpenSites([]string{"go.dev"})
	if fmt.Sprintf("%+v", d) == was {
		t.Fatal("the control failed: nothing was turned on")
	}
	d.ResetLimits()
	if now := fmt.Sprintf("%+v", d); now != was {
		t.Errorf("after a reset:\n%s\nwant\n%s", now, was)
	}
}
