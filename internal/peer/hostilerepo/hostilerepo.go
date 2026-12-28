//go:build !windows

// Package hostilerepo plants Git repositories whose config runs a program, for tests that peer's own Git never does.
package hostilerepo

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Kinds are the shapes a seat can leave behind. Base must run before the worktree is made for the last two.
var Kinds = []string{"new", "staged", "deep", "pointer", "nested-pointer", "gitlink", "submodule"}

type Trap struct {
	t   testing.TB
	log string
	sh  string
}

func New(t testing.TB) *Trap {
	t.Helper()
	dir := t.TempDir()
	tr := &Trap{t: t, log: filepath.Join(dir, "ran"), sh: filepath.Join(dir, "mark.sh")}
	tr.write(tr.sh, "#!/bin/sh\necho \"$1\" >> '"+tr.log+"'\ncase $1 in clean|textconv) cat;; esac\nexit 0\n", 0o755)
	return tr
}

func (tr *Trap) write(path, body string, perm os.FileMode) {
	tr.t.Helper()
	if err := os.WriteFile(path, []byte(body), perm); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr *Trap) git(dir string, args ...string) string {
	tr.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		tr.t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

// Base commits what a kind needs in the repository the worktree is cut from.
func (tr *Trap) Base(repo, kind string) {
	tr.t.Helper()
	if kind != "gitlink" && kind != "submodule" {
		return
	}
	head := tr.git(repo, "rev-parse", "HEAD")
	tr.git(repo, "update-index", "--add", "--cacheinfo", "160000,"+head[:len(head)-1]+",nest")
	if kind == "submodule" {
		tr.write(filepath.Join(repo, ".gitmodules"), "[submodule \"nest\"]\n\tpath = nest\n\turl = ./nest\n\tignore = none\n", 0o644)
		tr.git(repo, "add", ".gitmodules")
	}
	tr.git(repo, "commit", "-q", "-m", "link")
}

func (tr *Trap) arm(gitDir string) {
	tr.t.Helper()
	inc := filepath.Join(gitDir, "more")
	tr.write(inc, fmt.Sprintf("[filter \"x\"]\n\tclean = %[1]s clean\n\tprocess = %[1]s process\n[diff \"x\"]\n\tcommand = %[1]s diffcmd\n\ttextconv = %[1]s textconv\n[diff]\n\texternal = %[1]s external\n[core]\n\tfsmonitor = %[1]s fsmonitor\n\tsshCommand = %[1]s ssh\n\tpager = %[1]s pager\n[remote \"origin\"]\n\turl = ssh://t@example.invalid/x\n\tpromisor = true\n\tpartialclonefilter = blob:none\n", tr.sh), 0o644)
	tr.git(filepath.Dir(gitDir), "--git-dir="+gitDir, "config", "include.path", inc)
	if err := os.MkdirAll(filepath.Join(gitDir, "hooks"), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	for _, h := range []string{"pre-commit", "post-commit", "reference-transaction", "post-index-change"} {
		tr.write(filepath.Join(gitDir, "hooks", h), "#!/bin/sh\nexec '"+tr.sh+"' hook-"+h+"\n", 0o755)
	}
}

func (tr *Trap) repo(dir string) {
	tr.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		tr.t.Fatal(err)
	}
	tr.git(dir, "init", "-q")
	tr.write(filepath.Join(dir, ".gitattributes"), "a.txt filter=x diff=x\n", 0o644)
	tr.write(filepath.Join(dir, "a.txt"), "one\n", 0o644)
	tr.git(dir, "add", ".")
	tr.git(dir, "commit", "-q", "-m", "n")
	tr.write(filepath.Join(dir, "a.txt"), "changed\n", 0o644)
	tr.arm(filepath.Join(dir, ".git"))
	if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	tr.write(filepath.Join(dir, ".git", "info", "attributes"), "* filter=x diff=x\n", 0o644)
}

func (tr *Trap) Plant(lane, kind string) {
	tr.t.Helper()
	nest := filepath.Join(lane, "nest")
	switch kind {
	case "new", "gitlink", "submodule":
		tr.repo(nest)
	case "staged":
		tr.repo(nest)
		tr.git(lane, "update-index", "--add", "nest")
	case "deep":
		tr.repo(nest)
		tr.repo(filepath.Join(nest, "inner"))
		tr.git(nest, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "filter.x.process=", "-c", "filter.x.clean=", "update-index", "--add", "inner")
	case "nested-pointer":
		tr.repo(filepath.Join(lane, "real"))
		if err := os.MkdirAll(nest, 0o755); err != nil {
			tr.t.Fatal(err)
		}
		tr.write(filepath.Join(nest, ".git"), "gitdir: "+filepath.Join(lane, "real", ".git")+"\n", 0o644)
		tr.write(filepath.Join(nest, ".gitattributes"), "a.txt filter=x diff=x\n", 0o644)
		tr.write(filepath.Join(nest, "a.txt"), "changed\n", 0o644)
	case "pointer":
		own := filepath.Join(lane, "own.git")
		tr.git(lane, "clone", "-q", "--bare", ".", own)
		tr.git(lane, "--git-dir="+own, "config", "core.bare", "false")
		if err := os.Remove(filepath.Join(lane, ".git")); err != nil {
			tr.t.Fatal(err)
		}
		tr.write(filepath.Join(lane, ".git"), "gitdir: "+own+"\n", 0o644)
		tr.write(filepath.Join(lane, ".gitattributes"), "* filter=x diff=x\n", 0o644)
		tr.write(filepath.Join(lane, "README.md"), "changed\n", 0o644)
		tr.arm(own)
	default:
		tr.t.Fatalf("unknown kind %q", kind)
	}
	_ = os.Remove(tr.log)
}

// Quiet fails the test when a planted program ran since Plant.
func (tr *Trap) Quiet(during string) {
	tr.t.Helper()
	if ran, err := os.ReadFile(tr.log); err == nil {
		tr.t.Errorf("%s ran a planted program:\n%s", during, ran)
		_ = os.Remove(tr.log)
	}
}

// Live fails the test when plain Git does not run the trap, which would make Quiet prove nothing.
func (tr *Trap) Live(lane, kind string) {
	tr.t.Helper()
	dir := filepath.Join(lane, "nest")
	if kind == "pointer" {
		dir = lane
	}
	cmd := exec.Command("git", "status")
	cmd.Dir = dir
	_ = cmd.Run()
	if _, err := os.Stat(tr.log); err != nil {
		tr.t.Fatal("control: plain git status did not run the planted program")
	}
	_ = os.Remove(tr.log)
}
