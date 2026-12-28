package claude

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestLinuxSecretsClaimNeedsTheProcessWall(t *testing.T) {
	old := procwall.Check
	t.Cleanup(func() { procwall.Check = old })
	for _, c := range []struct {
		err  error
		want fence.Enforcement
	}{{nil, fence.Enforced}, {procwall.ErrUnavailable, fence.Honor}} {
		procwall.Check = func() error { return c.err }
		d := New(Config{})
		d.platform = "linux"
		if got := d.secretsProfile().Enforcement; got != c.want {
			t.Errorf("wall error %v: secrets %v, want %v", c.err, got, c.want)
		}
	}
}
