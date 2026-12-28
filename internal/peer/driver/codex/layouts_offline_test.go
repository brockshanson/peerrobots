//go:build darwin

package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/testutil/layouts"
)

func TestCodexWorksInEveryKindOfProjectFolder(t *testing.T) {
	first := newSplitLab(t, true, false)
	for kind, folder := range layouts.Projects(t, first.home) {
		for _, hire := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s hire=%t", kind, hire), func(t *testing.T) {
				t.Parallel()
				l := newSplitLab(t, hire, false)
				l.d.cfg.Getenv = first.d.cfg.Getenv
				l.d.cfg.Environ = first.d.cfg.Environ
				l.d.cfg.CodexHome, l.codexHome, l.home = first.codexHome, first.codexHome, first.home
				e := &driver.Engagement{EngagementID: "eng_01abc", Turn: 1, ModelRequested: splitCheckModel, Workdir: &folder}
				read := commandCall("cat main.txt; git log --oneline | wc -l; echo made > made")
				if hire {
					l.d.LimitReads()
				} else {
					l.d.ReadProject()
					place, err := project.Find(folder, l.home)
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
					read = commandCall(fmt.Sprintf("cat '%s'", filepath.Join(place.Dir, "main.txt")))
				}
				for turn := 1; turn <= 2; turn++ {
					l.model.Script(read)
					start := l.d.invoke
					if turn == 2 {
						start = l.d.resume
					}
					e.Turn = turn
					env, err := start(context.Background(), e, "go")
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
