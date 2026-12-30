package gemini

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func TestAgyVersionCheckRunsOutsideTheProject(t *testing.T) {
	b, err := bindAgyPath(envallowtest.OnlyOutside(t, "agy", "1.6.4"), agySourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := probeBoundAgyVersion(b); got != "1.6.4" {
		t.Errorf("version = %q", got)
	}
}
