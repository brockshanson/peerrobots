package seatfile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNoHooksIsNotAFolderASeatCanCreate(t *testing.T) {
	if got := noHooks("windows"); got != `core.hooksPath=\\.\NUL` {
		t.Errorf("windows = %q; a bare NUL is a folder name to git", got)
	}
	if got := noHooks("linux"); got != "core.hooksPath=/dev/null" && runtime.GOOS != "windows" {
		t.Errorf("linux = %q", got)
	}
}

func TestNoHooksIgnoresAPlantedNullFolder(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgSign=false"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	planted := filepath.Join(repo, "NUL")
	if runtime.GOOS == "windows" {
		planted = `\\?\` + planted
	}
	if err := os.Mkdir(planted, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(planted) })
	if err := os.WriteFile(planted+string(filepath.Separator)+"pre-commit", []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	git("-c", NoHooks, "commit", "-q", "--allow-empty", "-m", "test: x")
	control := exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "core.hooksPath=NUL", "commit", "-q", "--allow-empty", "-m", "test: y")
	if control.Run() == nil {
		t.Error("the planted hook had no effect, so this test proves nothing")
	}
}

func TestGitAtIgnoresTheCallersOwnGitVariables(t *testing.T) {
	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	dir := filepath.Join(repo, ".git")
	t.Setenv("GIT_COMMON_DIR", t.TempDir())
	if err := exec.Command("git", "--git-dir", dir, "rev-parse", "--git-common-dir").Run(); err == nil {
		t.Error("plain Git ignored the variable too, so this test proves nothing")
	}
	if out, err := GitAt(context.Background(), dir, "rev-parse", "--git-common-dir").CombinedOutput(); err != nil {
		t.Errorf("GitAt used another repository folder: %v\n%s", err, out)
	}
}
