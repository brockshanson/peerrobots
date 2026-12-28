//go:build !windows

package seatfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExcludeFromGitWritesOnlyToTheOwningRepository(t *testing.T) {
	for _, c := range []struct {
		name string
		want string
		at   func(t *testing.T, root, dir string)
	}{
		{"checkout", "work/.git/info/exclude", func(t *testing.T, root, dir string) { mkdir(t, dir, ".git") }},
		{"linked worktree", "repo/.git/info/exclude", func(t *testing.T, root, dir string) { linked(t, root, dir, "../repo/.git/worktrees/x") }},
		{"relative back-pointer", "repo/.git/info/exclude", func(t *testing.T, root, dir string) {
			linked(t, root, dir, "../repo/.git/worktrees/x")
			put(t, root, "repo/.git/worktrees/x/gitdir", "../../../../work/.git\n")
		}},
		{"linked git folder", "", func(t *testing.T, root, dir string) {
			mkdir(t, root, "repo/.git/info")
			link(t, filepath.Join(root, "repo", ".git"), filepath.Join(dir, ".git"))
		}},
		{"linked info folder", "", func(t *testing.T, root, dir string) {
			mkdir(t, root, "repo/.git/info")
			mkdir(t, dir, ".git")
			link(t, filepath.Join(root, "repo", ".git", "info"), filepath.Join(dir, ".git", "info"))
		}},
		{"hard-linked exclude", "", func(t *testing.T, root, dir string) {
			put(t, root, "outside", "mine\n")
			mkdir(t, dir, ".git/info")
			if err := os.Link(filepath.Join(root, "outside"), filepath.Join(dir, ".git/info/exclude")); err != nil {
				t.Fatal(err)
			}
		}},
		{"someone else's worktree", "", func(t *testing.T, root, dir string) {
			linked(t, root, dir, "../repo/.git/worktrees/x")
			mkdir(t, root, "other")
			put(t, root, "repo/.git/worktrees/x/gitdir", filepath.Join(root, "other", ".git")+"\n")
		}},
		{"no back-pointer", "", func(t *testing.T, root, dir string) {
			mkdir(t, root, "admin")
			put(t, dir, ".git", "gitdir: ../admin\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := mkdir(t, root, "work")
			c.at(t, root, dir)
			TrustGit(dir)
			ExcludeFromGit(dir, "/.tmp/", "peer")
			ExcludeFromGit(dir, "/.tmp/", "peer")
			var got []string
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if raw, readErr := os.ReadFile(p); err == nil && d.Type().IsRegular() && readErr == nil && strings.Contains(string(raw), "/.tmp/") {
					rel, _ := filepath.Rel(root, p)
					got = append(got, rel)
					if strings.Count(string(raw), "/.tmp/") != 1 {
						t.Errorf("%s = %q", rel, raw)
					}
				}
				return nil
			})
			if strings.Join(got, " ") != c.want {
				t.Errorf("wrote %q, want %q", got, c.want)
			}
		})
	}
}

func linked(t *testing.T, root, dir, pointer string) {
	t.Helper()
	put(t, dir, ".git", "gitdir: "+pointer+"\n")
	put(t, root, "repo/.git/worktrees/x/gitdir", filepath.Join(dir, ".git")+"\n")
}

func mkdir(t *testing.T, root, rel string) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func put(t *testing.T, root, rel, text string) {
	t.Helper()
	mkdir(t, root, filepath.Dir(rel))
	if err := os.WriteFile(filepath.Join(root, rel), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

func TestAdminDirRefusesARepositoryInsideTheFolder(t *testing.T) {
	dir := t.TempDir()
	admin := filepath.Join(dir, "fake", "worktrees", "x")
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{filepath.Join(dir, ".git"): "gitdir: " + admin, filepath.Join(admin, "gitdir"): filepath.Join(dir, ".git")} {
		if err := os.WriteFile(path, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := readAdminDir(dir); got != "" {
		t.Fatalf("readAdminDir = %q, which the seat wrote itself", got)
	}
}

func TestAdminDirRefusesARepositoryInsideTheFolderUnderAnotherName(t *testing.T) {
	top := t.TempDir()
	dir, alias := filepath.Join(top, "job"), filepath.Join(top, "alias")
	admin := filepath.Join(dir, "fake", "worktrees", "x")
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	link(t, dir, alias)
	above := filepath.Join(t.TempDir(), "above")
	link(t, top, above)
	names := []string{alias}
	if upper := filepath.Join(top, "JOB"); isDir(upper) {
		names = append(names, upper)
	}
	for _, name := range names {
		for path, body := range map[string]string{filepath.Join(dir, ".git"): "gitdir: " + filepath.Join(name, "fake", "worktrees", "x"), filepath.Join(admin, "gitdir"): filepath.Join(dir, ".git")} {
			if err := os.WriteFile(path, []byte(body+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, job := range []string{dir, filepath.Join(above, "job")} {
			if got := readAdminDir(job); got != "" {
				t.Errorf("readAdminDir(%s) = %q, which the seat wrote itself", job, got)
			}
		}
	}
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func TestAdminDirNeverNamesAPathTheSeatCanRedirect(t *testing.T) {
	top := t.TempDir()
	dir, repo := filepath.Join(top, "job"), filepath.Join(top, "repo", ".git")
	admin := filepath.Join(repo, "worktrees", "x")
	for _, d := range []string{dir, admin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link(t, repo, filepath.Join(dir, "l"))
	for path, body := range map[string]string{filepath.Join(dir, ".git"): "gitdir: " + filepath.Join(dir, "l", "worktrees", "x"), filepath.Join(admin, "gitdir"): filepath.Join(dir, ".git")} {
		if err := os.WriteFile(path, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := filepath.EvalSymlinks(admin)
	if err != nil {
		t.Fatal(err)
	}
	TrustGit(dir)
	if got := AdminDir(dir); got != want {
		t.Fatalf("AdminDir = %q, want %q: the seat can change the link in between", got, want)
	}
	t.Chdir(dir)
	if got := AdminDir("."); got != want {
		t.Fatalf("AdminDir of a relative folder = %q, want %q", got, want)
	}
}

func TestAJobCannotChangeWhichRepositoryPeerUses(t *testing.T) {
	top := t.TempDir()
	dir := mkdir(t, top, "job")
	linked(t, top, dir, "../repo/.git/worktrees/x")
	if got := AdminDir(dir); got != "" {
		t.Fatalf("AdminDir = %q for a folder peer was never told about", got)
	}
	TrustGit(dir)
	want, err := filepath.EvalSymlinks(filepath.Join(top, "repo", ".git", "worktrees", "x"))
	if err != nil {
		t.Fatal(err)
	}
	if !StillPointsHome(dir) {
		t.Error("an untouched worktree was refused")
	}
	put(t, top, "tmp/fake/worktrees/x/gitdir", filepath.Join(dir, ".git")+"\n")
	put(t, top, "other/.git/worktrees/x/gitdir", filepath.Join(top, "elsewhere", ".git")+"\n")
	link(t, filepath.Join(top, "tmp", "fake"), filepath.Join(dir, "l"))
	for _, target := range []string{filepath.Join(top, "tmp", "fake", "worktrees", "x"), filepath.Join(top, "other", ".git", "worktrees", "x"), filepath.Join(dir, "l", "worktrees", "x")} {
		put(t, dir, ".git", "gitdir: "+target+"\n")
		TrustGit(dir)
		if got := AdminDir(dir); got != want || StillPointsHome(dir) {
			t.Errorf("%s: AdminDir = %q, want %q; still points home = %t", target, got, want, StillPointsHome(dir))
		}
		ExcludeFromGit(dir, "/"+filepath.Base(filepath.Dir(filepath.Dir(target)))+"/", "a test")
	}
	for path, kept := range map[string]bool{"tmp/fake/info": false, "other/.git/info": false, "repo/.git/info": true} {
		if isDir(filepath.Join(top, path)) != kept {
			t.Errorf("%s written = %t, want %t", path, !kept, kept)
		}
	}
}

func TestExcludeFromGitNeverWritesWhereASwappedLinkLeads(t *testing.T) {
	top := t.TempDir()
	dir, at := filepath.Join(top, "job"), filepath.Join(top, "job", "l")
	real, decoy := filepath.Join(top, "real"), filepath.Join(top, "decoy")
	for _, d := range []string{dir, filepath.Join(real, "worktrees", "x"), filepath.Join(decoy, "worktrees", "x")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(t, dir, ".git", "gitdir: "+filepath.Join(at, "worktrees", "x")+"\n")
	put(t, real, "worktrees/x/gitdir", filepath.Join(dir, ".git")+"\n")
	link(t, real, at)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			next := filepath.Join(top, "next")
			if os.Symlink([]string{decoy, real}[i%2], next) == nil {
				_ = os.Rename(next, at)
			}
		}
	}()
	wrote := 0
	for range 2000 {
		adminDirs.Delete(adminKey(dir))
		TrustGit(dir)
		ExcludeFromGit(dir, "entry", "a test")
		if os.Remove(filepath.Join(real, "info", "exclude")) == nil {
			wrote++
		}
	}
	close(stop)
	<-done
	if wrote == 0 {
		t.Error("the real repository was never written, so this test proves nothing")
	}
	if _, err := os.Stat(filepath.Join(decoy, "info")); err == nil {
		t.Fatal("peer wrote to the folder the seat swapped in after the check")
	}
}
