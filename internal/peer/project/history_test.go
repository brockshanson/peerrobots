package project

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/filepattern"
)

func commit(t *testing.T, repo string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		put(t, repo, name, text)
	}
	git(t, repo, "add", "-Af", ".")
	git(t, repo, "commit", "-qm", "change")
}

func inCopy(t *testing.T, dst string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--git-dir", dst}, args...)...)
	cmd.Dir = filepath.Dir(dst)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

func everything(t *testing.T, dst string) string {
	t.Helper()
	return inCopy(t, dst, "--no-replace-objects", "cat-file", "--batch-all-objects", "--batch")
}

func TestTheHistoryCopyLeavesOutEveryHiddenFile(t *testing.T) {
	home, repo := world(t)
	hidden := map[string]string{
		".env": "SECRET-env", "sub/.ENV.local": "SECRET-local", "deep/er/.envrc": "SECRET-rc", "id_rsa": "SECRET-rsa",
		"certs/site.pem": "SECRET-pem", ".aws/config": "SECRET-aws", ".peerrobots/x": "SECRET-state",
		"named/file.txt": "SECRET-named", "folder/in/it.txt": "SECRET-folder", "notes.private": "SECRET-pattern", "böse/.env": "SECRET-utf8",
	}
	commit(t, repo, hidden)
	git(t, repo, "mv", "named/file.txt", "renamed.txt")
	commit(t, repo, map[string]string{"plain.txt": "plain text", "empty.txt": "", ".env.staging": ""})
	git(t, repo, "rm", "-rq", ".env", "sub/.ENV.local", "deep", "id_rsa", "certs", ".aws", ".peerrobots", "folder", "notes.private", "böse")
	git(t, repo, "commit", "-qm", "clean up")
	branch := strings.TrimSpace(runGit(t, repo, "symbolic-ref", "--short", "HEAD"))
	git(t, repo, "checkout", "-qb", "side", "HEAD~1")
	commit(t, repo, map[string]string{"side.env.txt": "side text", "x/.env": "SECRET-side"})
	git(t, repo, "tag", "-am", "old", "v1")
	git(t, repo, "checkout", "-q", branch)
	git(t, repo, "merge", "-q", "--no-ff", "--no-commit", "side")
	commit(t, repo, map[string]string{"in/merge/.env": "SECRET-merge"})
	git(t, repo, "branch", "-qD", "side")
	loose := put(t, home, "loose", "SECRET-loose")
	git(t, repo, "tag", "blob", strings.TrimSpace(runGit(t, repo, "hash-object", "-w", loose)))
	git(t, repo, "remote", "add", "a", "https://u:SECRET-token@example.com/r")

	p, err := Find(repo, home)
	if err != nil {
		t.Fatal(err)
	}
	pattern, err := filepattern.Parse("*.private")
	if err != nil {
		t.Fatal(err)
	}
	v, err := LookHiding(*p, filepath.Join(home, "state"), filepattern.List{pattern}, filepath.Join(repo, "Named", "file.txt"), filepath.Join(repo, "folder"))
	if err != nil || !v.HistoryClosed() {
		t.Fatalf("%+v %v", v, err)
	}
	dst := filepath.Join(home, "own", "history.git")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := v.CopyHistory(context.Background(), dst); err != nil {
		t.Fatal(err)
	}
	if text := everything(t, dst); strings.Contains(text, "SECRET") || !strings.Contains(text, "side text") {
		t.Errorf("the copy holds a hidden file, or not the rest: %s", text)
	}
	_ = filepath.WalkDir(dst, func(path string, d fs.DirEntry, _ error) error {
		if text, err := os.ReadFile(path); err == nil && strings.Contains(string(text), "SECRET") {
			t.Errorf("%s holds a secret", path)
		}
		return nil
	})
	log := inCopy(t, dst, "log", "-p", "-m", "--all")
	for _, want := range []string{"plain text", "side text", strings.TrimSpace(noBlob)} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q", want)
		}
	}
	if got, want := inCopy(t, dst, "rev-list", "--all"), runGit(t, repo, "rev-list", "--all"); got != want {
		t.Errorf("commits %q, want %q", got, want)
	}
	if got := inCopy(t, dst, "show", "HEAD:empty.txt"); got != "" {
		t.Errorf("an empty file shows %q", got)
	}
	if got := inCopy(t, dst, "symbolic-ref", "--short", "HEAD"); strings.TrimSpace(got) != branch {
		t.Errorf("HEAD is %q, want %q", got, branch)
	}
	if info, err := os.Stat(dst); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("others can open the copy: %v %v", info.Mode(), err)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func TestTheHistoryCopyOfAnOddRepository(t *testing.T) {
	home, repo := world(t)
	commit(t, repo, map[string]string{".env": "SECRET-1"})
	commit(t, repo, map[string]string{"b.txt": "second"})
	shallow := filepath.Join(home, "shallow")
	git(t, home, "clone", "-q", "--depth=1", "file://"+filepath.ToSlash(repo), shallow)
	tree := filepath.Join(home, "tree")
	git(t, repo, "worktree", "add", "-q", "--detach", tree, "HEAD~1")
	git(t, repo, "replace", strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD")), strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD~2")))
	for name, dir := range map[string]string{"shallow": shallow, "worktree": tree, "replaced": repo} {
		t.Run(name, func(t *testing.T) {
			v := look(t, home, dir)
			dst := filepath.Join(t.TempDir(), "h")
			if err := v.CopyHistory(context.Background(), dst); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(everything(t, dst), "SECRET") {
				t.Error("the copy holds a hidden file")
			}
			head := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
			if got := strings.TrimSpace(inCopy(t, dst, "rev-parse", "HEAD")); got != head {
				t.Errorf("HEAD %s, want %s", got, head)
			}
			inCopy(t, dst, "log", "-p", "--all")
		})
	}
}

func TestAHistoryThatCantBeCopiedLeavesNothing(t *testing.T) {
	home, repo := world(t)
	dst := filepath.Join(home, "h")
	gone := func(why string) {
		t.Helper()
		if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s left something: %v", why, err)
		}
	}
	if err := look(t, home, repo).CopyHistory(context.Background(), dst); !errors.Is(err, ErrNoHistory) {
		t.Fatalf("an open history: %v", err)
	}
	gone("an open history")
	commit(t, repo, map[string]string{".env": "SECRET-1", "b.txt": "text"})
	v := look(t, home, repo)
	old := maxHistoryKiB
	maxHistoryKiB = -1
	err := v.CopyHistory(context.Background(), dst)
	maxHistoryKiB = old
	if err == nil {
		t.Fatal("a history over the limit was copied")
	}
	gone("a large history")
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if err := v.CopyHistory(stopped, dst); err == nil {
		t.Fatal("a stopped copy worked")
	}
	gone("a stopped copy")
	id := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD:b.txt"))
	if err := os.Remove(filepath.Join(repo, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	if err := v.CopyHistory(context.Background(), dst); err == nil {
		t.Fatal("a damaged history was copied")
	}
	gone("a damaged history")
}
