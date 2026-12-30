package doctor

import (
	"context"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func TestDoctorRunsAgentsOutsideTheProject(t *testing.T) {
	if got, err := ProbeWithEnv(context.Background(), []string{"PATH=/usr/bin:/bin"}, envallowtest.OnlyOutside(t, "codex", "0.180.0"), "--version"); err != nil || got != "0.180.0" {
		t.Errorf("version = %q, %v", got, err)
	}
}
