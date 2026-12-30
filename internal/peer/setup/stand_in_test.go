package setup

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func TestSetupStartsAgentsOutsideTheProject(t *testing.T) {
	envallowtest.NodeAgent(t, "codex", "codex-cli 0.180.0")
	if out, err := DefaultEnv().Run("codex", "--version"); err != nil || string(out) != "codex-cli 0.180.0\n" {
		t.Errorf("answer = %q, %v", out, err)
	}
}
