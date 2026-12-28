//go:build darwin || linux

package codex

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/sharedfolders"
)

func TestCodexKeepsOutOfTheSharedFolders(t *testing.T) {
	for _, own := range []bool{false, true} {
		for _, tc := range []struct {
			name         string
			write, reads bool
			limit        func(*Driver) bool
		}{
			{"ask", false, false, (*Driver).LimitReads}, {"ask, reads anything", false, true, func(*Driver) bool { return true }},
			{"hire", true, false, (*Driver).LimitJobReads}, {"hire, reads anything", true, true, func(*Driver) bool { return true }},
		} {
			if own && runtime.GOOS != "darwin" {
				continue
			}
			t.Run(fmt.Sprintf("%s, peer's fence %v", tc.name, own), func(t *testing.T) {
				l := newSplitLab(t, tc.write, false)
				l.d.ResetLimits()
				if own && !l.d.LimitSecrets() || !tc.limit(l.d) {
					t.Fatal("a limit was refused")
				}
				dirs := sharedfolders.Plant(t)
				sharedfolders.Check(t, dirs, l.run(commandCall(sharedfolders.Script(dirs)))[0], tc.reads)
			})
		}
	}
}
