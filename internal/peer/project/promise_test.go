package project

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const token = "[remote \"origin\"]\n\turl = https://me:FAKETOKEN123@example.invalid/r.git\n"

func addToken(t *testing.T, git string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(git, "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(token); err != nil {
		t.Fatal(err)
	}
}

func commitEnv(t *testing.T, repo string) {
	t.Helper()
	put(t, repo, ".env", "K=v")
	git(t, repo, "add", "-f", ".")
	git(t, repo, "commit", "-qm", "e")
	git(t, repo, "rm", "-q", ".env")
	git(t, repo, "commit", "-qm", "gone")
}

func readable(v View, path string) bool {
	return (holds(v.Dir, path) || v.Git != "" && holds(v.Git, path)) &&
		!slices.ContainsFunc(v.Hide, func(h string) bool { return holds(h, path) })
}

func wantClosed(t *testing.T, v View, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if readable(v, path) {
		t.Errorf("%s is readable; dir %s git %q notes %q", path, v.Dir, v.Git, v.Notes)
	}
}

func TestPromiseHistoryIsCheckedWhenGitRefuses(t *testing.T) {
	for _, why := range []string{"control", "another owner", "no git program", "newer format"} {
		t.Run(why, func(t *testing.T) {
			home, repo := world(t)
			commitEnv(t, repo)
			addToken(t, filepath.Join(repo, ".git"))
			switch why {
			case "another owner":
				t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
			case "no git program":
				t.Setenv("PATH", t.TempDir())
			case "newer format":
				git(t, repo, "config", "core.repositoryformatversion", "1")
				git(t, repo, "config", "extensions.fromTheFuture", "x")
			}
			wantClosed(t, look(t, home, repo), filepath.Join(repo, ".git", "config"))
		})
	}
}

func TestPromiseAFolderThatBecomesARepositoryIsCheckedNextTurn(t *testing.T) {
	home, _ := world(t)
	dir := filepath.Join(home, "plain")
	put(t, dir, "a", "a")
	p, err := Find(dir, home)
	if err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	addToken(t, filepath.Join(dir, ".git"))
	v, err := Look(*p, filepath.Join(dir, ".peerrobots"))
	if err != nil {
		t.Fatal(err)
	}
	wantClosed(t, v, filepath.Join(dir, ".git", "config"))
}

func TestPromiseBareLayouts(t *testing.T) {
	home, repo := world(t)
	commitEnv(t, repo)
	outer := filepath.Join(home, "work", "layout")
	put(t, outer, "readme", "x")
	bare := filepath.Join(outer, ".bare")
	git(t, repo, "clone", "-q", "--bare", repo, bare)
	addToken(t, bare)
	put(t, outer, ".git", "gitdir: ./.bare\n")
	git(t, outer, "worktree", "add", "-q", filepath.Join(outer, "main"))
	addToken(t, filepath.Join(repo, ".git"))
	for name, c := range map[string][2]string{
		"top of a .bare layout": {outer, bare},
		"control: its worktree": {filepath.Join(outer, "main"), bare},
	} {
		t.Run(name, func(t *testing.T) { wantClosed(t, look(t, home, c[0]), filepath.Join(c[1], "config")) })
	}
	for _, inside := range []string{bare, filepath.Join(repo, ".git"), filepath.Join(repo, ".git", "hooks")} {
		p, err := Find(inside, home)
		if err != nil {
			t.Fatal(err)
		}
		if v, err := Look(*p, filepath.Join(home, ".peerrobots")); err == nil {
			t.Errorf("%s opened as a project: %+v", inside, v)
		}
	}
}

func TestPromiseASeparateRepositoryIsAlwaysClosed(t *testing.T) {
	for _, name := range []string{"backup.git", "mirror", ".bare"} {
		t.Run(name, func(t *testing.T) {
			home, repo := world(t)
			other := filepath.Join(repo, name)
			git(t, repo, "clone", "-q", "--bare", repo, other)
			addToken(t, other)
			wantClosed(t, look(t, home, repo), filepath.Join(other, "config"))
		})
	}
}

func TestPromiseWorktreeSettingDoesNotMoveTheProject(t *testing.T) {
	home, repo := world(t)
	private := put(t, home, "Documents/diary.txt", "x")
	git(t, repo, "config", "core.worktree", "../../../Documents")
	wantClosed(t, look(t, home, repo), private)
}

func TestPromiseGitFileDoesNotOpenAnotherRepository(t *testing.T) {
	home, repo := world(t)
	unpacked := filepath.Join(home, "Downloads", "x")
	put(t, unpacked, ".git", "gitdir: ../../work/repo/.git\n")
	wantClosed(t, look(t, home, unpacked), filepath.Join(repo, ".git", "HEAD"))
}

func TestPromiseCommondirDoesNotOpenAnotherRepository(t *testing.T) {
	home, repo := world(t)
	unpacked := filepath.Join(home, "Downloads", "x")
	put(t, unpacked, ".git/HEAD", "ref: refs/heads/master\n")
	put(t, unpacked, ".git/commondir", "../../../work/repo/.git\n")
	wantClosed(t, look(t, home, unpacked), filepath.Join(repo, ".git", "HEAD"))
}

func TestPromiseGitEnvironmentDoesNotMoveTheProject(t *testing.T) {
	home, repo := world(t)
	other := filepath.Join(home, "work", "other")
	put(t, other, "a", "a")
	git(t, other, "init", "-q")
	git(t, other, "add", ".")
	git(t, other, "commit", "-qm", "x")
	addToken(t, filepath.Join(other, ".git"))
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	v := look(t, home, other)
	wantClosed(t, v, filepath.Join(other, ".git", "config"))
	wantClosed(t, v, filepath.Join(repo, ".git", "HEAD"))
}

func TestPromiseSubmoduleHistoryIsChecked(t *testing.T) {
	for _, c := range []struct {
		name, part string
		linked     bool
	}{
		{"control", "part", false}, {"in a linked worktree", "part", true}, {"named logs", "vendor/logs", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, repo := world(t)
			other := filepath.Join(home, "other")
			put(t, other, "x", "x")
			git(t, other, "init", "-q")
			commitEnv(t, other)
			dir := repo
			if c.linked {
				dir = filepath.Join(home, "work", "tree")
				git(t, repo, "worktree", "add", "-q", dir)
			}
			git(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", other, c.part)
			out, err := exec.Command("git", "-C", filepath.Join(dir, c.part), "rev-parse", "--absolute-git-dir").Output()
			if err != nil {
				t.Fatal(err)
			}
			wantClosed(t, look(t, home, dir), filepath.Join(strings.TrimSpace(string(out)), "HEAD"))
		})
	}
}

func TestPromiseLinksOut(t *testing.T) {
	home, repo := world(t)
	private := put(t, home, "Documents/diary.txt", "x")
	if err := os.Symlink(filepath.Dir(private), filepath.Join(repo, "docs")); err != nil {
		t.Fatal(err)
	}
	wantClosed(t, look(t, home, repo), private)
}

func TestPromiseCredentialStoreInGitFolder(t *testing.T) {
	home, repo := world(t)
	git(t, repo, "config", "credential.helper", "store --file .git/credentials")
	put(t, repo, ".git/credentials", "https://me:FAKETOKEN123@example.invalid\n")
	wantClosed(t, look(t, home, repo), filepath.Join(repo, ".git", "credentials"))
}

func TestPromiseTheWindowsHomeIsNotAProject(t *testing.T) {
	old := onWSL
	t.Cleanup(func() { onWSL = old })
	me := "/me"
	for _, wsl := range []bool{true, false} {
		onWSL = func() bool { return wsl }
		for dir, home := range map[string]bool{
			"/mnt": true, "/mnt/c/Users": true, "/mnt/c/Users" + me: true, "/mnt/C/users" + me: true,
			"/mnt/c/Users" + me + "/src/app": false, "/mnt/c/src": false, "/mnt/data": false, "/home" + me: false,
		} {
			if got := aroundWindowsHome(dir); got != (home && wsl) {
				t.Errorf("WSL %t: %s counts as the Windows home: %t", wsl, dir, got)
			}
		}
	}
}
