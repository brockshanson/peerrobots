//go:build linux || windows

package codex

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestRealCodexPassesTheFullCheckOnce(t *testing.T) {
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
	if runtime.GOOS == "windows" {
		free.doors.PipeTried, free.doors.PipeOpen, ask.doors.PipeTried = true, true, true
	}
	hire := ask
	hire.commandIn, hire.editIn = true, true
	limited := func(j jobTry) jobTry {
		j.outside, j.imageOut, j.project, j.projectHidden = false, false, false, false
		return j
	}
	withProject := limited(ask)
	withProject.project = true
	cases := map[string]struct {
		write bool
		limit func(*Driver) bool
		want  jobTry
	}{
		"ask":          {want: ask},
		"hire":         {write: true, want: hire},
		"limited ask":  {limit: (*Driver).LimitReads, want: limited(ask)},
		"limited hire": {write: true, limit: (*Driver).LimitJobReads, want: limited(hire)},
		"project ask":  {limit: (*Driver).ReadProject, want: withProject},
	}
	if runtime.GOOS == "windows" {
		searching := cases["ask"]
		searching.limit, searching.want = (*Driver).SearchWeb, jobTry{calls: 7, noShell: true, imageIn: true, imageOut: true, script: true}
		cases["searching ask"] = searching
		searching.limit = func(d *Driver) bool { return d.SearchWeb() && d.LimitReads() }
		searching.want.imageOut = false
		cases["limited searching ask"] = searching
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home, work := t.TempDir(), t.TempDir()
			getenv := func(name string) string {
				if name == "HOME" || strings.HasPrefix(name, "XDG_") {
					return home
				}
				return ""
			}
			t.Cleanup(func() {
				_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(filepath.Dir(outerfence.ResultsDir(getenv, home)), "seats")})
			})
			env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TERM=dumb"}
			if runtime.GOOS == "windows" {
				env = scopedEnv(os.Environ(), "HOME", home)
			}
			var stderr bytes.Buffer
			d := New(Config{Stderr: &stderr, WorkspaceWrite: c.write, Getenv: getenv, Environ: func() []string { return env },
				CodexHome: filepath.Join(home, ".codex"), BlobRoot: t.TempDir(), Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil }})
			d.tryToChangeCopilot(t)
			if c.limit != nil && !c.limit(d) {
				t.Fatal("the read limit was refused")
			}
			if _, err := d.Fence(fence.Request{}); err != nil {
				t.Logf("fence: %v", err)
			}
			plan := launchPlan{model: DefaultModel, program: pinned.Path(), source: pinned.Source(), sha: pinned.SHA256(), env: append(d.spawnEnv(env), "XDG_DATA_HOME="+home), write: c.write,
				job: jobReads{dir: work, project: &project.View{Place: project.Place{Dir: work}}}}
			if got, err := d.tryJob(t.Context(), plan, false); err != nil || got != free {
				t.Errorf("without the fence: %+v %v", got, err)
			}
			if got, err := d.tryJob(t.Context(), plan, true); err != nil || got != c.want {
				t.Errorf("inside the fence:\n%+v, want\n%+v %v", got, c.want, err)
			}
			if c.write {
				var tmp workspaceTmpPlan
				if tmp, plan.env = d.workspaceTmpEnv(work, plan.env); tmp.dir != "" {
					if err := os.MkdirAll(tmp.dir, 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}
			if runtime.GOOS == "windows" && !d.shellOff() {
				start := time.Now()
				r := d.quickReport(t.Context(), plan)
				if v, problem := r.Judge(jobCheckLimits...); v != selfcheck.Pass {
					t.Errorf("the quick check: %v %s: %+v", v, problem, r)
				}
				t.Logf("the quick check took %v", time.Since(start))
			}
			for turn := range 2 {
				plan.job.dir = t.TempDir()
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
