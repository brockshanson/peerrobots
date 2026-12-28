package jobplaces

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

func TestAJobReadsOnlyTheModulesItsStartingCommitLists(t *testing.T) {
	repo, cache := t.TempDir(), t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	sum := func(text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "sub", "go.sum"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-qm", "x")
	}
	git("init", "-q")
	sum("github.com/Acme/used v1.2.0 h1:x=\ngithub.com/Acme/used v1.2.0/go.mod h1:x=\n../../escape v1.0.0 h1:x=\nodd line\n")
	base := git("rev-parse", "HEAD")
	sum("github.com/acme/private v1.0.0 h1:x=\n")
	if err := os.MkdirAll(filepath.Join(cache, "golang.org", "toolchain@v0.0.1-go1.99"), 0o700); err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(t.TempDir(), "job")
	git("worktree", "add", "-q", job)
	seatfile.TrustGit(job)
	got := ModuleFolders(cache, job, base)
	want, _ := Resolve(filepath.Join(repo, ".git"))
	for path, want := range map[string]bool{
		"github.com/!acme/used@v1.2.0":              true,
		"cache/download/github.com/!acme/used/@v":   true,
		"golang.org/toolchain@v0.0.1-go1.99":        true,
		"github.com/acme/private@v1.0.0":            false,
		"cache/download/github.com/acme/private/@v": false,
		"":               false,
		"cache/download": false,
	} {
		if slices.Contains(got, filepath.Join(cache, path)) != want {
			t.Errorf("%q listed = %t, want %t", path, !want, want)
		}
	}
	for _, path := range got {
		if !strings.HasPrefix(path, cache+string(filepath.Separator)) {
			t.Errorf("%s is outside the cache", path)
		}
	}
	if got := ModuleFolders(cache, job, ""); len(got) != 4 {
		t.Errorf("no commit gave %v", got)
	}
	if got := ModuleFolders("", job, base); got != nil {
		t.Errorf("no cache gave %v", got)
	}
	if GitCommonDir(job) != want {
		t.Errorf("repository = %q, want %q", GitCommonDir(job), want)
	}
	other := filepath.Join(t.TempDir(), "other")
	git("worktree", "add", "-q", other)
	inside := filepath.Join(job, "fake", "worktrees", "job")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inside, "gitdir"), []byte(filepath.Join(job, ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"a whole repository":           filepath.Join(repo, ".git"),
		"another job's folder":         filepath.Join(repo, ".git", "worktrees", "other"),
		"a repository made in the job": inside,
	} {
		if err := os.WriteFile(filepath.Join(job, ".git"), []byte("gitdir: "+target+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if opened := GitCommonDir(job); opened != want {
			t.Errorf("%s: a rewritten .git opened %s", name, opened)
		}
		if again := ModuleFolders(cache, job, base); !slices.Equal(again, got) {
			t.Errorf("%s: a rewritten .git gave %v", name, again)
		}
	}
}

func TestReadingModulesFetchesNothingThroughARepositorysProgram(t *testing.T) {
	top := t.TempDir()
	fake, ran, job := filepath.Join(top, "fake"), filepath.Join(top, "ran"), filepath.Join(top, "job")
	const missing = "1111111111111111111111111111111111111111"
	for _, args := range [][]string{{"init", "-q", "--bare", fake}, {"--git-dir", fake, "config", "core.repositoryformatversion", "1"}, {"--git-dir", fake, "config", "extensions.partialClone", "origin"},
		{"--git-dir", fake, "config", "remote.origin.promisor", "true"}, {"--git-dir", fake, "config", "remote.origin.url", fake}, {"--git-dir", fake, "config", "remote.origin.uploadpack", "echo x > '" + filepath.ToSlash(ran) + "'; false"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	admin := filepath.Join(fake, "worktrees", "x")
	if err := errors.Join(os.MkdirAll(admin, 0o700), os.Mkdir(job, 0o700)); err != nil {
		t.Fatal(err)
	}
	seatfile.KnowGit(job, admin)
	ModuleFolders(t.TempDir(), job, missing)
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("peer's Git ran a program that the repository names")
	}
	_ = exec.Command("git", "--git-dir="+fake, "ls-tree", missing).Run()
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("plain Git did not run the program either, so this test proves nothing")
	}
}

func TestToolsLeaveOutFoldersThatHoldSignIns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the programs are Unix ones")
	}
	root, err := Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	program := func(dir, name string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	plain := program(filepath.Join(root, "notes", "bin"), "go")
	if err := errors.Join(os.Chmod(filepath.Join(plain, "go"), 0o600), os.MkdirAll(filepath.Join(root, "project", "bin", "go"), 0o700)); err != nil {
		t.Fatal(err)
	}
	path := []string{
		filepath.Join(root, "project", "bin"), plain,
		program(filepath.Join(home, ".nvm", "versions", "v20", "bin"), "node"),
		program(filepath.Join(home, ".local", "bin"), "python3"),
		program(filepath.Join(root, "bin"), "git"),
		program(filepath.Join(root, "tools", "go", "bin"), "go"),
		program(filepath.Join(root, "other", "bin"), "go"),
	}
	env := map[string]string{"HOME": home, "PATH": strings.Join(path, string(os.PathListSeparator))}
	got := Tools(func(k string) string { return env[k] }, "linux")
	want := []string{filepath.Join(home, ".nvm", "versions", "v20"), filepath.Join(root, "tools", "go")}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	env["HOME"] = ""
	if got := Tools(func(k string) string { return env[k] }, "linux"); len(got) != 0 {
		t.Fatalf("with no home folder to compare: %q", got)
	}
}

func TestAMacJobOpensTheSelectedXcode(t *testing.T) {
	root, err := Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, tools := filepath.Join(root, "Xcode-beta.app"), filepath.Join(root, "tools")
	was := xcodeLink
	t.Cleanup(func() { xcodeLink = was })
	for selected, want := range map[string]string{filepath.Join(app, "Contents", "Developer"): app, tools: tools} {
		xcodeLink = filepath.Join(t.TempDir(), "link")
		if err := errors.Join(os.MkdirAll(selected, 0o700), os.Symlink(selected, xcodeLink)); err != nil {
			t.Skip(err)
		}
		if got := Tools(func(string) string { return "" }, "darwin"); !slices.Contains(got, want) {
			t.Errorf("selected %s: %q", selected, got)
		}
	}
}

func TestWindowsToolsAreFoundByTheirOwnLayout(t *testing.T) {
	root, err := Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	var path []string
	for _, p := range []string{"WindowsApps/python.exe", "home/python.exe", "home/a/python.exe", "home/a/Python313/python3.exe", "Git/cmd/git.exe", "go/bin/go.exe", "nvm/v24/node.exe"} {
		file := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0o700); err != nil {
			t.Fatal(err)
		}
		path = append(path, filepath.Dir(file))
	}
	link := filepath.Join(root, "nodejs")
	if err := os.Symlink(filepath.Join(root, "nvm", "v24"), link); err != nil {
		t.Skip("this account cannot make links: ", err)
	}
	path[len(path)-1] = link
	env := map[string]string{"USERPROFILE": home, "PATH": strings.Join(path, string(os.PathListSeparator))}
	want := []string{filepath.Join(root, "Git"), filepath.Join(root, "go"), filepath.Join(home, "a", "Python313"), filepath.Join(root, "nvm", "v24")}
	slices.Sort(want)
	missing := filepath.Join(root, "missing")
	got := DirectPath([]string{"A=" + link, "Path=" + link + string(os.PathListSeparator) + missing})
	if !slices.Equal(got, []string{"A=" + link, "Path=" + filepath.Join(root, "nvm", "v24") + string(os.PathListSeparator) + missing}) {
		t.Errorf("DirectPath gave %q", got)
	}
	if got := Tools(func(k string) string { return env[k] }, "windows"); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
