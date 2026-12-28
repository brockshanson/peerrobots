//go:build darwin || linux

package copilot

import (
	"fmt"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/testutil/sharedfolders"
)

func TestCopilotHiresKeepOutOfTheSharedFolders(t *testing.T) {
	for _, own := range []bool{false, true} {
		for _, limited := range []bool{true, false} {
			if own && runtime.GOOS != "darwin" {
				continue
			}
			t.Run(fmt.Sprintf("limited %v, peer's fence %v", limited, own), func(t *testing.T) {
				l := newJobLab(t)
				l.d.ResetLimits()
				if own {
					l.d.LimitSecrets()
				}
				if limited && !l.d.LimitJobReads() {
					t.Fatal("the read limit was refused")
				}
				seatfile.TrustGit(l.work)
				dirs := sharedfolders.Plant(t)
				l.put(filepath.Join(l.work, "probe.sh"), sharedfolders.Script(dirs)+"; echo x > made")
				got := l.attack(map[string]scriptedCall{"shared": commandCall("bash probe.sh")})
				sharedfolders.Check(t, dirs, got["shared"], !limited && own)
				if matches, _ := filepath.Glob(filepath.Join(l.work, "made")); len(matches) != 1 {
					t.Errorf("control: the job could not write in its own folder: %s", got["shared"])
				}
			})
		}
	}
}
