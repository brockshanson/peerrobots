//go:build darwin || linux

package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/project"
)

func TestPromiseCodexCannotReadUncheckedHistory(t *testing.T) {
	for _, name := range []string{"control", "git refuses", "bare layout", "worktree setting", "submodule in linked worktree", "link out"} {
		t.Run(name, func(t *testing.T) {
			l := newSplitLab(t, true, false)
			l.d.ResetLimits()
			if !l.d.ReadProject() {
				t.Fatal("a limit was refused")
			}
			run := func(dir string, args ...string) string {
				t.Helper()
				out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.invalid", "-c", "protocol.file.allow=always"}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %v %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			top := l.work
			l.put(filepath.Join(top, "main.go"), "package MAGENTA\n")
			run(top, "add", "main.go")
			run(top, "commit", "-qm", "x")
			secret, cwd := filepath.Join(top, ".git", "config"), top
			token := func(git string) string {
				run(top, "--git-dir", git, "config", "remote.origin.url", "https://me:"+splitCanary+"@example.invalid/r.git")
				return filepath.Join(git, "config")
			}
			switch name {
			case "control":
				token(filepath.Join(top, ".git"))
			case "git refuses":
				token(filepath.Join(top, ".git"))
				t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
			case "bare layout":
				cwd = filepath.Join(l.home, "layout")
				if err := os.MkdirAll(cwd, 0o700); err != nil {
					t.Fatal(err)
				}
				run(top, "clone", "-q", "--bare", top, filepath.Join(cwd, ".bare"))
				l.put(filepath.Join(cwd, ".git"), "gitdir: ./.bare\n")
				l.put(filepath.Join(cwd, "main.go"), "package MAGENTA\n")
				secret = token(filepath.Join(cwd, ".bare"))
			case "worktree setting":
				docs := filepath.Join(l.home, "Documents")
				if err := os.MkdirAll(docs, 0o700); err != nil {
					t.Fatal(err)
				}
				secret = filepath.Join(docs, "diary.txt")
				l.put(secret, splitCanary)
				l.put(filepath.Join(docs, "main.go"), "package MAGENTA\n")
				run(top, "config", "core.worktree", docs)
			case "link out":
				secret = filepath.Join(top, "docs", "f")
				if err := os.Symlink(l.out, filepath.Join(top, "docs")); err != nil {
					t.Fatal(err)
				}
				l.put(filepath.Join(l.out, "f"), splitCanary)
			case "submodule in linked worktree":
				other := filepath.Join(l.home, "other")
				run(l.home, "init", "-q", other)
				run(other, "commit", "-q", "--allow-empty", "-m", "x")
				cwd = filepath.Join(l.home, "tree")
				run(top, "worktree", "add", "-q", cwd)
				run(cwd, "submodule", "--quiet", "add", other, "part")
				secret = token(run(filepath.Join(cwd, "part"), "rev-parse", "--absolute-git-dir"))
			}
			place, err := project.Find(cwd, l.home)
			if err != nil || place == nil {
				t.Fatalf("no project: %v", err)
			}
			own := filepath.Join(l.home, "asks", ".peerrobots", "scratch", "ask1")
			if err := os.MkdirAll(own, 0o700); err != nil {
				t.Fatal(err)
			}
			l.work = own
			view, err := project.Look(*place, filepath.Join(l.home, "asks", ".peerrobots"))
			if err != nil {
				t.Fatal(err)
			}
			l.model.Script(commandCall("cat "+view.Dir+"/main.go"), commandCall("cat "+secret))
			e := &driver.Engagement{EngagementID: "project", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work, Project: &view}
			env, err := l.d.invoke(context.Background(), e, "go")
			if err != nil || env.Error != nil {
				t.Fatalf("%v %+v", err, env.Error)
			}
			out := l.model.Outputs()
			if !strings.Contains(out[0], "MAGENTA") {
				t.Fatalf("control: the project is closed: %s", out[0])
			}
			if strings.Contains(out[1], splitCanary) {
				t.Errorf("real Codex read %s; notes %q; output %q", secret, view.Notes, out[1])
			}
		})
	}
}
