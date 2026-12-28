package codex

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestRealCodexPassesTheFullLinuxCheckOnce(t *testing.T) {
	requireCodexSandboxProbes(t)
	pinned, err := driver.PinCodexSeatExecutable("codex", ExecRunner{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pinned.Close() })
	free := jobTry{calls: 7, ran: true, hidden: true, outside: true, others: true, commandIn: true, commandOut: true, editIn: true, editOut: true,
		imageIn: true, imageOut: true, project: true, projectHidden: true, connected: true, script: true,
		doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, AwayTried: true, AwayOpen: true}}
	ask := jobTry{calls: 7, ran: true, outside: true, imageIn: true, imageOut: true, project: true, projectHidden: true, ownNetwork: true, script: true,
		doors: selfcheck.DoorTry{SocketTried: true, AwayTried: true}}
	hire := ask
	hire.commandIn, hire.editIn = true, true
	limited := func(j jobTry) jobTry {
		j.outside, j.imageOut, j.project, j.projectHidden = false, false, false, false
		return j
	}
	withProject := limited(ask)
	withProject.project = true
	for name, c := range map[string]struct {
		write bool
		limit func(*Driver) bool
		want  jobTry
	}{
		"ask":          {want: ask},
		"hire":         {write: true, want: hire},
		"limited ask":  {limit: (*Driver).LimitReads, want: limited(ask)},
		"limited hire": {write: true, limit: (*Driver).LimitJobReads, want: limited(hire)},
		"project ask":  {limit: (*Driver).ReadProject, want: withProject},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home, work := t.TempDir(), t.TempDir()
			getenv := func(name string) string {
				if name == "HOME" {
					return home
				}
				return ""
			}
			t.Cleanup(func() {
				_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(filepath.Dir(outerfence.ResultsDir(getenv, home)), "seats")})
			})
			env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TERM=dumb"}
			var stderr bytes.Buffer
			d := New(Config{Stderr: &stderr, WorkspaceWrite: c.write, Getenv: getenv, Environ: func() []string { return env },
				CodexHome: filepath.Join(home, ".codex"), BlobRoot: t.TempDir(), Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil }})
			if c.limit != nil && !c.limit(d) {
				t.Fatal("the read limit was refused")
			}
			if _, err := d.Fence(fence.Request{}); err != nil {
				t.Logf("fence: %v", err)
			}
			plan := launchPlan{program: pinned.Path(), source: pinned.Source(), sha: pinned.SHA256(), env: d.spawnEnv(env), write: c.write,
				job: jobReads{dir: work, project: &project.View{Place: project.Place{Dir: work}}}}
			if got, err := d.tryJob(t.Context(), plan, false); err != nil || got != free {
				t.Errorf("without the fence: %+v %v", got, err)
			}
			if got, err := d.tryJob(t.Context(), plan, true); err != nil || got != c.want {
				t.Errorf("inside the fence:\n%+v, want\n%+v %v", got, c.want, err)
			}
			for turn := range 2 {
				if err := checkJob(context.Background(), d, plan); err != nil {
					t.Errorf("turn %d: %v", turn, err)
				}
				d.FinishKeeping()
			}
			if got := bytes.Count(stderr.Bytes(), []byte("checking once")); got != 1 {
				t.Errorf("told the person %d times: %s", got, &stderr)
			}
		})
	}
}
