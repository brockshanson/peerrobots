package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAskAtCleanupKeepsWhatAJunctionLeadsTo(t *testing.T) {
	repo, outside := t.TempDir(), t.TempDir()
	kept := filepath.Join(outside, "a.txt")
	for _, p := range []string{filepath.Join(repo, "a.txt"), kept} {
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	path, _, err := createAskAtWorktree(repo, t.TempDir(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(path, "leak"), outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v\n%s", err, out)
	}
	if err := removeAskAtWorktree(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("the file outside was deleted: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the worktree is still there")
	}
}
