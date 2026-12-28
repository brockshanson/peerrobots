package gemini

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/testutil/layouts"
)

func TestAgyWorksInEveryKindOfProjectFolder(t *testing.T) {
	agy := realAgy(t)
	home := homeOutsideTemp(t)
	for kind, folder := range layouts.Projects(t, home) {
		for _, hire := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s hire=%t", kind, hire), func(t *testing.T) {
				t.Parallel()
				d, _, stderr := jobFixture(t, nil)
				d.cfg.Getenv = func(key string) string { return map[string]string{agyBinEnv: agy, "HOME": home}[key] }
				d.cfg.OwnFence, d.cfg.WorkspaceWrite, d.cfg.Ask, d.cfg.RealHome = true, true, !hire, home
				d.ResetLimits()
				e := &driver.Engagement{EngagementID: "eng_01abc", Workdir: &folder}
				call := agyCommand("cat main.txt; git log --oneline | wc -l; echo made > made")
				if hire {
					if !d.LimitJobReads() {
						t.Skip("no tested job fence for this agy version")
					}
				} else {
					if !d.ReadProject() {
						t.Fatal("the project limit was refused")
					}
					place, err := project.Find(folder, home)
					if err != nil || place == nil {
						t.Fatal(place, err)
					}
					view, err := project.Look(*place, filepath.Join(place.Dir, ".peerrobots"))
					if err != nil {
						t.Fatal(err)
					}
					own := filepath.Join(place.Dir, ".peerrobots", "scratch", e.EngagementID)
					if err := os.MkdirAll(own, 0o700); err != nil {
						t.Fatal(err)
					}
					e.Workdir, e.Project, e.OwnScratch = &own, &view, true
					call = selfcheck.Call{Tool: "read_file", Input: map[string]any{"Path": filepath.Join(place.Dir, "main.txt")}}
				}
				for turn := 1; turn <= 2; turn++ {
					google, model := scriptedGoogle(t, call)
					d.cfg.Runner = offlineAgy{url: google.URL, program: agy, fenced: true}
					start := d.Invoke
					if turn == 2 {
						start = d.Resume
					}
					e.Turn = turn
					env, err := start(t.Context(), e, "go")
					if err != nil || env.Error != nil {
						t.Fatalf("turn %d: %v %+v\n%s", turn, err, env.Error, stderr)
					}
					if out := model.Outputs(); len(out) == 0 || !strings.Contains(out[len(out)-1], "MAGENTA") {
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
