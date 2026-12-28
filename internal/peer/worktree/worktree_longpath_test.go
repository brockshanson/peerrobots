package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreate_PastMaxPath(t *testing.T) {
	repoRoot := gitTestRepo(t)
	nested := filepath.Join(repoRoot, strings.Repeat("n", 60), strings.Repeat("e", 60))
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(nested, "deep.txt"), "deep\n")
	gitRun(t, repoRoot, "-c", "core.longpaths=true", "add", "-A")
	gitRun(t, repoRoot, "-c", "core.longpaths=true", "commit", "-q", "-m", "deep file")

	// The worktree DIRECTORY stays under ~240 chars: Git for Windows refuses
	// `worktree add` into a directory past that even with core.longpaths
	// (measured 2026-10-08, git 2.51.0.windows.2). Files under it may run
	// past MAX_PATH, which is what this test crosses; without core.longpaths
	// the same add exits 128 and leaves deep.txt missing.
	root := filepath.Join(t.TempDir(), strings.Repeat("w", 40), strings.Repeat("t", 40))
	id := "eng_longpath_test"
	path, err := Create(context.Background(), repoRoot, root, id, BranchName("codex", id), "HEAD")
	if err != nil {
		t.Fatalf("Create past MAX_PATH: %v", err)
	}
	deep := filepath.Join(path, strings.Repeat("n", 60), strings.Repeat("e", 60), "deep.txt")
	if len(deep) <= 260 {
		t.Fatalf("fixture path is only %d chars; the test must cross MAX_PATH", len(deep))
	}
	// TrimSpace: the fixture repo inherits the host's autocrlf.
	if got, err := os.ReadFile(deep); err != nil || strings.TrimSpace(string(got)) != "deep" {
		t.Fatalf("deep file in the new worktree = %q, %v", got, err)
	}
}
