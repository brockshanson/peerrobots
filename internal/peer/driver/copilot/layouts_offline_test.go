//go:build darwin

package copilot

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/testutil/layouts"
)

func TestCopilotWorksInEveryKindOfProjectFolder(t *testing.T) {
	first := newJobLab(t)
	for kind, folder := range layouts.Projects(t, first.user) {
		for _, hire := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s hire=%t", kind, hire), func(t *testing.T) {
				t.Parallel()
				l := newJobLab(t)
				l.user, l.work = first.user, folder
				cfg := l.d.cfg
				cfg.RealHome, cfg.Environ = first.user, first.d.cfg.Environ
				e := &driver.Engagement{EngagementID: "job", ModelRequested: jobCheckModel, Workdir: &folder}
				call := commandCall("cat main.txt; git log --oneline | wc -l; echo made > made")
				if hire {
					l.d = NewHire(cfg)
					l.d.LimitJobReads()
				} else {
					cfg.WorkspaceWrite = false
					l.d = New(cfg)
					l.d.ReadProject()
					place, err := project.Find(folder, l.user)
					if err != nil || place == nil {
						t.Fatal(place, err)
					}
					view, err := project.Look(*place, filepath.Join(place.Dir, ".peerrobots"))
					if err != nil {
						t.Fatal(err)
					}
					own := filepath.Join(place.Dir, ".peerrobots", "scratch", "job")
					if err := os.MkdirAll(own, 0o700); err != nil {
						t.Fatal(err)
					}
					e.Workdir, e.Project, e.OwnScratch = &own, &view, true
					call = scriptedCall{Tool: "view", Input: map[string]string{"path": filepath.Join(place.Dir, "main.txt")}}
				}
				l.d.LimitSecrets()
				for turn := 1; turn <= 2; turn++ {
					l.model.Script(call)
					start := l.d.Invoke
					if turn == 2 {
						start = l.d.Resume
					}
					e.Turn = turn
					env, err := start(t.Context(), e, "go")
					if err != nil || env.Error != nil {
						t.Fatalf("turn %d: %v %+v", turn, err, env.Error)
					}
					if out := l.model.Outputs(); len(out) != 1 || !strings.Contains(out[0], "MAGENTA") {
						t.Errorf("turn %d: %q", turn, out)
					}
					e.Continuation = &driver.EngagementContinuation{Kind: string(env.Continuation.Kind), ID: env.Continuation.ID}
				}
				if _, err := os.Stat(filepath.Join(folder, "made")); hire && err != nil {
					t.Error(err)
				}
			})
		}
	}
}
