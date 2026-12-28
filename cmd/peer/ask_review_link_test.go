//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReviewReadsNoFileThroughALink(t *testing.T) {
	outside, workspace := t.TempDir(), t.TempDir()
	key := filepath.Join(outside, "key")
	if err := os.WriteFile(key, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	for at, target := range map[string]string{"docs": outside, "leaf": key} {
		if err := os.Symlink(target, filepath.Join(workspace, at)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(key, filepath.Join(workspace, "hard")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"docs/key", "leaf", "hard"} {
		if data, err := readReviewWorktreeFile(workspace, path); err == nil {
			t.Errorf("%s = %q", path, data)
		}
	}
}
