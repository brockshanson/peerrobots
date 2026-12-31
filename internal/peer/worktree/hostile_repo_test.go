//go:build !windows

package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/hostilerepo"
)

func hostileLane(t *testing.T, kind string) (tr *hostilerepo.Trap, repo, lane, branch, base string) {
	t.Helper()
	repo = gitTestRepo(t)
	tr = hostilerepo.New(t)
	tr.Base(repo, kind)
	base = strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	branch = BranchName("codex", "eng_hostile")
	lane, err := Create(context.Background(), repo, filepath.Join(t.TempDir(), "worktrees"), "eng_hostile", branch, base)
	if err != nil {
		t.Fatal(err)
	}
	tr.Plant(lane, kind)
	tr.Live(lane, kind)
	return tr, repo, lane, branch, base
}

func TestHostileRepositoryNeverRunsInPeersGit(t *testing.T) {
	ctx := context.Background()
	for _, kind := range hostilerepo.Kinds {
		t.Run(kind, func(t *testing.T) {
			tr, repo, lane, branch, base := hostileLane(t, kind)
			if _, err := Inspect(ctx, repo, lane, branch, base); err != nil {
				t.Fatal(err)
			}
			tr.Quiet("inspect before capture")
			res, err := Capture(ctx, repo, lane, branch, base, "capture")
			if err != nil {
				t.Fatal(err)
			}
			tr.Quiet("capture")
			if err := os.WriteFile(filepath.Join(lane, "later.txt"), []byte("later\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Capture(ctx, repo, lane, branch, base, "again"); err != nil {
				t.Fatal(err)
			}
			tr.Quiet("second capture")
			st, err := Inspect(ctx, repo, lane, branch, base)
			if err != nil {
				t.Fatal(err)
			}
			tr.Quiet("inspect after capture")
			l, err := OpenLane(ctx, lane, repo)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := l.Command(ctx, "diff", base).Output(); err != nil {
				t.Fatal(err)
			}
			if _, err := l.Command(ctx, "diff", "--numstat", base).Output(); err != nil {
				t.Fatal(err)
			}
			tr.Quiet("diff")
			if err := l.CheckPointer(); (err != nil) != (kind == "pointer") {
				t.Fatalf("CheckPointer = %v", err)
			}
			archive, err := DoIn(ctx, repo, lane, branch, filepath.Join(t.TempDir(), "archive"), "eng_hostile")
			if err != nil {
				t.Fatal(err)
			}
			tr.Quiet("archive")
			if kind != "pointer" {
				if len(res.NestedRepositories) == 0 || res.NestedRepositories[0] != "nest" {
					t.Fatalf("NestedRepositories = %q, want nest named", res.NestedRepositories)
				}
				if !strings.Contains(st.StatusOutput, "nest/ (a Git repository of its own") {
					t.Fatalf("status does not name the nested repository: %+v", st)
				}
				if err := RefuseHiddenOrDirty(ctx, repo, lane); err == nil {
					t.Fatal("a folder holding a nested repository passed the removal gate")
				}
				if err := Destroy(ctx, repo, lane, branch, base, DestroyOptions{Archive: archive}); err == nil {
					t.Fatal("removed a worktree whose nested repository was saved nowhere else")
				}
				if _, err := os.Stat(filepath.Join(lane, "nest", "a.txt")); err != nil {
					t.Fatal(err)
				}
			}
			tr.Quiet("removal gate")
			_ = Destroy(ctx, repo, lane, branch, base, DestroyOptions{Archive: archive, Destructive: true, Actor: "someone"})
			tr.Quiet("destructive removal")
		})
	}
}

func TestCheckLinkKeepsOnlyTheRepositorysOwnLink(t *testing.T) {
	ctx, repo := context.Background(), gitTestRepo(t)
	if err := os.Symlink("shared", filepath.Join(repo, ".agents")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", ".agents")
	gitRun(t, repo, "commit", "-q", "-m", "link")
	base := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	path := filepath.Join(t.TempDir(), "lane")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", path)
	lane, err := OpenLane(ctx, path, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lane.CheckLink(ctx, base, ".agents"); err != nil {
		t.Fatalf("the repository's own link: %v", err)
	}
	if err := os.Symlink("shared", filepath.Join(path, "made")); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(filepath.Join(path, ".agents")), os.Symlink(t.TempDir(), filepath.Join(path, ".agents"))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".agents", "made"} {
		if _, err := lane.CheckLink(ctx, base, name); err == nil {
			t.Errorf("%s: a link the hire made was accepted", name)
		}
	}
}

func TestCallerGitInsideAHiresWorktree(t *testing.T) {
	for _, kind := range hostilerepo.Kinds {
		t.Run(kind, func(t *testing.T) {
			repo := gitTestRepo(t)
			tr := hostilerepo.New(t)
			tr.Base(repo, kind)
			lane := filepath.Join(repo, ".peerrobots", "worktrees", "eng_x")
			gitRun(t, repo, "worktree", "add", "-q", "--detach", lane)
			tr.Plant(lane, kind)
			tr.Live(lane, kind)
			for _, args := range [][]string{{"status", "--porcelain"}, {"diff", "HEAD"}, {"diff", "--cached"}, {"rev-parse", "HEAD"}} {
				if out, err := CallerGit(context.Background(), lane, args...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
				tr.Quiet(strings.Join(args, " "))
			}
			for _, dir := range []string{"nest", "worktrees/eng_y"} {
				inner := filepath.Join(lane, filepath.FromSlash(dir))
				if err := os.MkdirAll(inner, 0o755); err != nil {
					t.Fatal(err)
				}
				if enclosingCheckout(inner) == lane {
					continue
				}
				if out, err := CallerGit(context.Background(), inner, "diff", "HEAD").CombinedOutput(); err == nil {
					t.Errorf("git ran in %s: %s", dir, out)
				}
				tr.Quiet("diff in " + dir)
			}
		})
	}
}

func TestCallerGitRefusesAHireFolderNoRepositoryClaims(t *testing.T) {
	for _, name := range []string{".peerrobots/worktrees/eng_x", "custom-root/eng_0123456789abcdefghjkmnpqrs"} {
		tr, lane := hostilerepo.New(t), filepath.Join(t.TempDir(), filepath.FromSlash(name))
		if err := os.MkdirAll(lane, 0o755); err != nil {
			t.Fatal(err)
		}
		tr.Plant(lane, "new")
		for _, dir := range []string{lane, filepath.Join(lane, "nest")} {
			if out, err := CallerGit(context.Background(), dir, "diff", "HEAD").CombinedOutput(); err == nil {
				t.Errorf("git ran in %s: %s", dir, out)
			}
			tr.Quiet("diff")
		}
	}
}

func TestCreateRunsNoHookFromTheNewCheckout(t *testing.T) {
	repo := gitTestRepo(t)
	canary := filepath.Join(t.TempDir(), "ran")
	if err := os.MkdirAll(filepath.Join(repo, ".husky"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".husky", "post-checkout"), []byte("#!/bin/sh\necho x >> '"+filepath.ToSlash(canary)+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", ".husky")
	gitRun(t, repo, "update-index", "--chmod=+x", ".husky/post-checkout")
	gitRun(t, repo, "commit", "-q", "-m", "hook")
	gitRun(t, repo, "config", "core.hooksPath", ".husky")
	if _, err := Create(context.Background(), repo, t.TempDir(), "eng_x", "peer/x", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(canary); err == nil {
		t.Fatal("a hook from the new checkout ran outside the sandbox")
	}
}
