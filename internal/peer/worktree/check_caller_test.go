package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	} else if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v\n%s", err, out)
	}
}

func TestCheckCallerFindsPeersFoldersByAnyName(t *testing.T) {
	repo, other, custom := gitTestRepo(t), gitTestRepo(t), t.TempDir()
	t.Setenv("PEER_ASK_AT_WORKTREE_ROOT", custom)
	ctx := context.Background()
	swap := func(dir string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.ToSlash(other)+"/.git\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	at := filepath.Join(repo, ".peerrobots", "ask-at", "ask-12")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", at)
	link := filepath.Join(t.TempDir(), "link")
	linkFolder(t, at, link)
	if err := CheckCaller(ctx, link); err != nil {
		t.Fatal(err)
	}
	swap(at)
	reaped := filepath.Join(repo, ".peerrobots", "worktrees", "eng_gone")
	swap(reaped)
	swap(filepath.Join(custom, "ask-3"))
	dirs := []string{at, link, reaped, filepath.Join(custom, "ask-3")}
	if upper := filepath.Join(repo, ".peerrobots", "ASK-AT", "ASK-12"); samePlace(upper, at) {
		dirs = append(dirs, upper)
	}
	for _, dir := range dirs {
		if err := CheckCaller(ctx, dir); err == nil {
			t.Errorf("%s was accepted", dir)
		}
	}
	separate := t.TempDir()
	gitRun(t, separate, "init", "-q", "--separate-git-dir", filepath.Join(t.TempDir(), "git"))
	plain := filepath.Join(repo, "notes", "ask-12")
	swap(plain)
	for _, dir := range []string{separate, plain, custom} {
		if err := CheckCaller(ctx, dir); err != nil {
			t.Errorf("a folder peer didn't make was refused: %v", err)
		}
	}
}

func TestCheckCallerLeavesTheUsersOwnFoldersAlone(t *testing.T) {
	repo, top := gitTestRepo(t), t.TempDir()
	for _, name := range []string{"worktrees/eng_billing", "worktrees/ENG_0123456789ABCDEFGHJKMNPQRSX", "ask-at/ask-me", "ask-12", "eng_123"} {
		dir := filepath.Join(top, filepath.FromSlash(name))
		gitRun(t, repo, "worktree", "add", "-q", "--detach", dir)
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(CheckCaller(context.Background(), dir), CheckCaller(context.Background(), filepath.Join(dir, "sub"))); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
	exact := filepath.Join(top, "case", "ENG_0123456789ABCDEFGHJKMNPQRS")
	if err := os.MkdirAll(exact, 0o755); err != nil {
		t.Fatal(err)
	}
	folds := samePlace(exact, filepath.Join(top, "case", strings.ToLower(filepath.Base(exact))))
	if got := hireFolder(exact) != ""; got != folds {
		t.Errorf("another case counts as a hire's folder = %v, but the disk treats it as the same name = %v", got, folds)
	}
}

func TestCheckCallerKnowsAFolderKeptOutsideTheRepository(t *testing.T) {
	ctx, repo, other, root := context.Background(), gitTestRepo(t), gitTestRepo(t), filepath.Join(t.TempDir(), "worktrees")
	id := "eng_0123456789abcdefghjkmnpqrs"
	lane, err := Create(ctx, repo, root, id, "hire-x", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckCaller(ctx, lane); err != nil {
		t.Errorf("an untouched folder was refused: %v", err)
	}
	pointer, err := os.ReadFile(filepath.Join(lane, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lane, ".git"), []byte("gitdir: "+filepath.ToSlash(other)+"/.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused := func(why, want string) {
		t.Helper()
		err := CheckCaller(ctx, lane)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), fromYourProject) || errors.Unwrap(err) != nil || strings.Contains(err.Error(), "rev-parse") {
			t.Errorf("%s: %v", why, err)
		}
	}
	refused("swapped", "git worktree repair")
	if err := os.WriteFile(filepath.Join(lane, ".git"), pointer, 0o644); err != nil {
		t.Fatal(err)
	}
	note := recordPath(lane)
	if err := os.Rename(note, note+".away"); err != nil {
		t.Fatal(err)
	}
	refused("no record", "can't check")
	if err := os.Rename(note+".away", note); err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, repo, lane, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if !missing(note) {
		t.Error("the record outlived the folder")
	}
	inside, err := Create(ctx, repo, ".peerrobots/worktrees", id, "hire-y", "HEAD")
	if err != nil || !missing(recordPath(inside)) {
		t.Errorf("a folder inside the repository needs no record: %v", err)
	}
}

func TestCheckCallerAllowsTheSettingsGitCopies(t *testing.T) {
	ctx, repo := context.Background(), gitTestRepo(t)
	gitRun(t, repo, "sparse-checkout", "set", "--no-cone", "/*")
	at := filepath.Join(repo, ".peerrobots", "ask-at", "ask-7")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", at)
	copied := filepath.Join(repo, ".git", "worktrees", "ask-7", "config.worktree")
	if missing(copied) {
		t.Fatal("this Git copies no settings, so the test shows nothing")
	}
	if err := CheckCaller(ctx, at); err != nil {
		t.Fatal(err)
	}
	if err := RefuseHiddenOrDirty(ctx, repo, at); err != nil {
		t.Errorf("a sparse checkout with nothing changed: %v", err)
	}
	shared := filepath.Join(repo, ".git", "config.worktree")
	for key, value := range map[string]string{"core.fsmonitor": "touch /ran", "core.worktree": repo} {
		if key == "core.worktree" {
			gitRun(t, repo, "config", "--file", shared, key, value)
		}
		gitRun(t, repo, "config", "--file", copied, key, value)
		if err := CheckCaller(ctx, at); err == nil || !strings.Contains(err.Error(), "differs") || !strings.Contains(err.Error(), fromYourProject) {
			t.Errorf("%s, which Git did not copy: %v", key, err)
		}
		if err := RefuseHiddenOrDirty(ctx, repo, at); err == nil || !strings.Contains(err.Error(), "differs") {
			t.Errorf("%s, before the folder is removed: %v", key, err)
		}
		gitRun(t, repo, "config", "--file", copied, "--unset", key)
	}
	for _, file := range []string{shared, copied} {
		gitRun(t, repo, "config", "--file", file, "include.path", "extra")
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(copied), "extra"), []byte("[core]\n\tfsmonitor = planted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := gitRun(t, at, "config", "--get", "core.fsmonitor"); !strings.Contains(out, "planted") {
		t.Fatalf("Git did not read the included file, so the test shows nothing: %q", out)
	}
	if err := CheckCaller(ctx, at); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Errorf("a copied include that reads a file beside the folder's settings: %v", err)
	}
	for _, file := range []string{shared, copied} {
		gitRun(t, repo, "config", "--file", file, "--unset", "include.path")
	}
	gitRun(t, repo, "config", "sparse.expectFilesOutsideOfPatterns", "true")
	tracked := strings.Fields(gitRun(t, at, "ls-files"))[0]
	gitRun(t, at, "update-index", "--skip-worktree", tracked)
	if err := os.WriteFile(filepath.Join(at, tracked), []byte("hidden\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RefuseHiddenOrDirty(ctx, repo, at); err == nil {
		t.Error("changed bytes behind an index flag passed in a sparse checkout")
	}
}

func TestAJobsOwnFolderDoesNotNameItsRepository(t *testing.T) {
	ctx, repo := context.Background(), gitTestRepo(t)
	at := filepath.Join(repo, ".peerrobots", "worktrees", "eng_1")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", at)
	if err := os.Mkdir(filepath.Join(at, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := pinLane(ctx, repo, at); err != nil {
		t.Fatalf("control: %v", err)
	}
	for _, from := range []string{at, filepath.Join(at, "sub")} {
		if _, err := pinLane(ctx, from, at); err == nil || !strings.HasSuffix(err.Error(), "from "+resolvePath(repo)) {
			t.Errorf("%s was asked which repository the job belongs to: %v", from, err)
		}
	}
	away, err := Create(ctx, repo, filepath.Join(t.TempDir(), "worktrees"), "eng_away", "hire-away", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pinLane(ctx, away, away); err == nil || !strings.HasSuffix(err.Error(), "from "+resolvePath(repo)) {
		t.Errorf("a folder kept outside the repository: %v", err)
	}
}

func TestCheckCallerNamesTheRepairForAMovedProject(t *testing.T) {
	ctx, repo := context.Background(), filepath.Join(t.TempDir(), "old")
	if err := os.Rename(gitTestRepo(t), repo); err != nil {
		t.Fatal(err)
	}
	lane, err := Create(ctx, repo, ".peerrobots/worktrees", "eng_x", "hire-x", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	moved := repo + "-moved"
	if err := os.Rename(repo, moved); err != nil {
		t.Fatal(err)
	}
	lane = filepath.Join(moved, strings.TrimPrefix(lane, repo))
	if err := CheckCaller(ctx, lane); err == nil || !strings.Contains(err.Error(), "git worktree repair \"") || !strings.Contains(err.Error(), fromYourProject) {
		t.Fatalf("%v", err)
	}
	gitRun(t, moved, "worktree", "repair", lane)
	if err := CheckCaller(ctx, lane); err != nil {
		t.Errorf("still refused after the repair: %v", err)
	}
}
