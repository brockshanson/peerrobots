package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func newTempGitRepoSubdir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	cmd := exec.Command("git", "init", "-q", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	sub := filepath.Join(root, "nested", "subdir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	return sub
}

func chdirT(t *testing.T, dir string) {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
}

func TestBlobRootFromEnv_Default(t *testing.T) {
	sub := newTempGitRepoSubdir(t)
	chdirT(t, sub)
	repo := filepath.Dir(filepath.Dir(sub))
	repo, _ = filepath.EvalSymlinks(repo)
	want := filepath.Join(repo, ".peerrobots", "blobs")
	if got := blobRootFromEnv(func(string) string { return "" }); got != want {
		t.Fatalf("root consistency: got %q want %q", got, want)
	}
}
func TestBlobRootFromEnv_Override(t *testing.T) {
	want := "/tmp/custom-blobs"
	if got := blobRootFromEnv(func(k string) string {
		if k == "PEER_BLOB_ROOT" {
			return want
		}
		return ""
	}); got != want {
		t.Fatalf("legacy alias lost: %q != %q", got, want)
	}
}

func TestScratchRootFromEnv_Default(t *testing.T) {
	sub := newTempGitRepoSubdir(t)
	chdirT(t, sub)
	repo := filepath.Dir(filepath.Dir(sub))
	repo, _ = filepath.EvalSymlinks(repo)
	want := filepath.Join(repo, ".peerrobots", "scratch")
	if got := scratchRootFromEnv(func(string) string { return "" }); got != want {
		t.Fatalf("root consistency: got %q want %q", got, want)
	}
}
func TestScratchRootFromEnv_Override(t *testing.T) {
	want := "/tmp/custom-scratch"
	if got := scratchRootFromEnv(func(k string) string {
		if k == "PEER_SCRATCH_ROOT" {
			return want
		}
		return ""
	}); got != want {
		t.Fatalf("legacy alias lost: %q != %q", got, want)
	}
}

func TestWorktreeRootFromEnv_Default(t *testing.T) {
	sub := newTempGitRepoSubdir(t)
	chdirT(t, sub)
	repo := filepath.Dir(filepath.Dir(sub))
	repo, _ = filepath.EvalSymlinks(repo)
	want := filepath.Join(repo, ".peerrobots", "worktrees")
	if got := worktreeRootFromEnv(func(string) string { return "" }); got != want {
		t.Fatalf("root consistency: got %q want %q", got, want)
	}
}
func TestWorktreeRootFromEnv_Override(t *testing.T) {
	want := "/tmp/custom-worktrees"
	if got := worktreeRootFromEnv(func(k string) string {
		if k == "PEER_WORKTREE_ROOT" {
			return want
		}
		return ""
	}); got != want {
		t.Fatalf("legacy alias lost: %q != %q", got, want)
	}
}

func TestArchiveRootFromEnv_Default(t *testing.T) {
	sub := newTempGitRepoSubdir(t)
	chdirT(t, sub)
	repo := filepath.Dir(filepath.Dir(sub))
	repo, _ = filepath.EvalSymlinks(repo)
	want := filepath.Join(repo, ".peerrobots", "archive")
	if got := archiveRootFromEnv(func(string) string { return "" }); got != want {
		t.Fatalf("root consistency: got %q want %q", got, want)
	}
}
func TestArchiveRootFromEnv_Override(t *testing.T) {
	want := "/tmp/custom-archive"
	if got := archiveRootFromEnv(func(k string) string {
		if k == "PEER_ARCHIVE_ROOT" {
			return want
		}
		return ""
	}); got != want {
		t.Fatalf("legacy alias lost: %q != %q", got, want)
	}
}

func TestEnvelopeRootFromEnv_Default(t *testing.T) {
	sub := newTempGitRepoSubdir(t)
	chdirT(t, sub)
	repo := filepath.Dir(filepath.Dir(sub))
	repo, _ = filepath.EvalSymlinks(repo)
	want := filepath.Join(repo, ".peerrobots", "envelopes")
	if got := envelopeRootFromEnv(func(string) string { return "" }); got != want {
		t.Fatalf("root consistency: got %q want %q", got, want)
	}
}
func TestEnvelopeRootFromEnv_Override(t *testing.T) {
	want := "/tmp/custom-envelopes"
	if got := envelopeRootFromEnv(func(k string) string {
		if k == "PEER_ENVELOPE_ROOT" {
			return want
		}
		return ""
	}); got != want {
		t.Fatalf("legacy alias lost: %q != %q", got, want)
	}
}

func TestWorkflowPendingRootFromEnv_Default(t *testing.T) {
	sub := newTempGitRepoSubdir(t)
	chdirT(t, sub)
	repo := filepath.Dir(filepath.Dir(sub))
	repo, _ = filepath.EvalSymlinks(repo)
	want := filepath.Join(repo, ".peerrobots", "harness-workflow-boundaries")
	if got := workflowPendingRootFromEnv(func(string) string { return "" }); got != want {
		t.Fatalf("root consistency: got %q want %q", got, want)
	}
}
func TestWorkflowPendingRootFromEnv_Override(t *testing.T) {
	want := "/tmp/custom-harness-workflow-boundaries"
	if got := workflowPendingRootFromEnv(func(k string) string {
		if k == "PEER_WORKFLOW_PENDING_ROOT" {
			return want
		}
		return ""
	}); got != want {
		t.Fatalf("legacy alias lost: %q != %q", got, want)
	}
}
