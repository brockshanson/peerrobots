//go:build !windows

package copilot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAHireNeedsGitButNotGo(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := linkHireBuildTools(t.TempDir()); err == nil {
		t.Error("a hire without git was accepted")
	}
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := linkHireBuildTools(dir); err != nil {
		t.Errorf("a computer without Go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	if err := linkHireBuildTools(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"git", "go"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
}
