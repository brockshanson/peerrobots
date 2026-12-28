package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "config", "user.email", "test@example.com")
	gitRun(t, dir, "config", "user.name", "test")
	writeTestFile(t, filepath.Join(dir, "README.md"), "initial\n")
	gitRun(t, dir, "add", "README.md")
	gitRun(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testWorktree(t *testing.T) (repoRoot, path, branch, id string) {
	t.Helper()
	repoRoot = gitTestRepo(t)
	id = "eng_worktree_test"
	branch = BranchName("codex", id)
	var err error
	path, err = Create(context.Background(), repoRoot, filepath.Join(t.TempDir(), "worktrees"), id, branch, "HEAD")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return repoRoot, path, branch, id
}

func archivedWorktree(t *testing.T, repoRoot, path, branch, id string) Archive {
	t.Helper()
	archive, err := DoIn(context.Background(), repoRoot, path, branch, filepath.Join(t.TempDir(), "archive"), id)
	if err != nil {
		t.Fatalf("DoIn: %v", err)
	}
	return archive
}

func assertWorktreeIntact(t *testing.T, repoRoot, path, branch string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("worktree should remain at %s: %v", path, err)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "branch", "--list", branch)); got == "" {
		t.Fatalf("branch %s should remain", branch)
	}
}

func assertWorktreeGone(t *testing.T, repoRoot, path, branch string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree should be removed, stat err=%v", err)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "branch", "--list", branch)); got != "" {
		t.Fatalf("branch %s should be gone, got %q", branch, got)
	}
}

func TestDestroy_RequiresArchive_W1(t *testing.T) {
	repoRoot, path, branch, _ := testWorktree(t)
	err := Destroy(context.Background(), repoRoot, path, branch, "HEAD", DestroyOptions{})
	if err == nil || !strings.Contains(err.Error(), "preserve before destroy is not optional") {
		t.Fatalf("expected missing archive refusal, got %v", err)
	}
	assertWorktreeIntact(t, repoRoot, path, branch)
}

func TestDestroy_ReverifiesArchiveArtifacts_W2(t *testing.T) {
	for _, artifact := range []string{"bundle", "tarball"} {
		t.Run(artifact, func(t *testing.T) {
			repoRoot, path, branch, id := testWorktree(t)
			writeTestFile(t, filepath.Join(path, "unique.txt"), "lane-only commit\n")
			gitRun(t, path, "add", "unique.txt")
			gitRun(t, path, "commit", "-qm", "lane-only commit")
			archive := archivedWorktree(t, repoRoot, path, branch, id)
			missing := archive.BundlePath
			if artifact == "tarball" {
				missing = archive.TarPath
			}
			if err := os.Remove(missing); err != nil {
				t.Fatal(err)
			}
			err := Destroy(context.Background(), repoRoot, path, branch, "HEAD", DestroyOptions{Archive: archive})
			if err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("expected missing artifact error naming %s, got %v", missing, err)
			}
			assertWorktreeIntact(t, repoRoot, path, branch)
		})
	}
}

func TestDestroy_RefusesDirtyWithoutDestructive_W3(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	archive := archivedWorktree(t, repoRoot, path, branch, id)
	writeTestFile(t, filepath.Join(path, "dirty.txt"), "uncommitted\n")
	err := Destroy(context.Background(), repoRoot, path, branch, "HEAD", DestroyOptions{Archive: archive})
	if !errors.Is(err, ErrNeedsDestructive) {
		t.Fatalf("expected ErrNeedsDestructive, got %v", err)
	}
	assertWorktreeIntact(t, repoRoot, path, branch)
}

func TestDestroy_RefusesDirtyWithoutActor_W4(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	archive := archivedWorktree(t, repoRoot, path, branch, id)
	writeTestFile(t, filepath.Join(path, "dirty.txt"), "uncommitted\n")
	err := Destroy(context.Background(), repoRoot, path, branch, "HEAD", DestroyOptions{Archive: archive, Destructive: true})
	if !errors.Is(err, ErrNeedsDestructive) {
		t.Fatalf("expected ErrNeedsDestructive, got %v", err)
	}
	assertWorktreeIntact(t, repoRoot, path, branch)
}

func TestDestroy_DirtyWithApproval_W5(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	archive := archivedWorktree(t, repoRoot, path, branch, id)
	writeTestFile(t, filepath.Join(path, "dirty.txt"), "uncommitted\n")
	if err := Destroy(context.Background(), repoRoot, path, branch, "HEAD", DestroyOptions{Archive: archive, Destructive: true, Actor: "someone"}); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	assertWorktreeGone(t, repoRoot, path, branch)
}

func TestDestroy_RefusesCleanUnmergedBranch_W6(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "committed.txt"), "ahead\n")
	gitRun(t, path, "add", "committed.txt")
	gitRun(t, path, "commit", "-q", "-m", "ahead")
	archive := archivedWorktree(t, repoRoot, path, branch, id)
	err := Destroy(context.Background(), repoRoot, path, branch, "HEAD", DestroyOptions{Archive: archive})
	if !errors.Is(err, ErrNeedsDestructive) {
		t.Fatalf("expected ErrNeedsDestructive, got %v", err)
	}
	assertWorktreeIntact(t, repoRoot, path, branch)
}

func TestDestroy_AllowsCleanMergedBranch_W7(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	archive := archivedWorktree(t, repoRoot, path, branch, id)
	if err := Destroy(context.Background(), repoRoot, path, branch, "HEAD", DestroyOptions{Archive: archive}); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	assertWorktreeGone(t, repoRoot, path, branch)
}

func TestDestroy_MisdirectedRepoRootChangesNothing_W12(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "committed.txt"), "ahead\n")
	gitRun(t, path, "add", "committed.txt")
	gitRun(t, path, "commit", "-q", "-m", "ahead")
	archive := archivedWorktree(t, repoRoot, path, branch, id)

	opts := DestroyOptions{Archive: archive, Destructive: true, Actor: "someone"}
	if err := Destroy(context.Background(), path, path, branch, "HEAD", opts); err == nil || !strings.Contains(err.Error(), "a job's own folder") {
		t.Fatalf("Destroy from inside the lane: %v", err)
	}
	assertWorktreeIntact(t, repoRoot, path, branch)
	if err := Destroy(context.Background(), repoRoot, path, branch, "HEAD", opts); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	assertWorktreeGone(t, repoRoot, path, branch)
}

func TestInspect_UntrackedOnlyIsDirty_W8(t *testing.T) {
	repoRoot, path, branch, _ := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "untracked.txt"), "only untracked\n")
	status, err := Inspect(context.Background(), repoRoot, path, branch, "HEAD")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !status.Dirty || !strings.Contains(status.StatusOutput, "?? untracked.txt") {
		t.Fatalf("untracked file must mark status dirty, got %+v", status)
	}
	assertWorktreeIntact(t, repoRoot, path, branch)
}

func TestDo_PreservesBundleAndUntrackedContent_W9(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "unique.txt"), "lane-only commit\n")
	gitRun(t, path, "add", "unique.txt")
	gitRun(t, path, "commit", "-qm", "lane-only commit")
	writeTestFile(t, filepath.Join(path, "untracked.txt"), "must survive archive\n")
	archive := archivedWorktree(t, repoRoot, path, branch, id)
	for _, artifact := range []string{archive.BundlePath, archive.TarPath} {
		info, err := os.Stat(artifact)
		if err != nil || info.Size() == 0 {
			t.Fatalf("artifact %s must exist and be non-empty, info=%v err=%v", artifact, info, err)
		}
	}
	gitRun(t, repoRoot, "bundle", "verify", archive.BundlePath)
	// Extract with the system tar, so the in-process writer is checked
	// against a real reader. The archive path is given relative to the
	// extract dir: GNU tar (Git Bash on windows) reads an absolute `C:\...`
	// as host:path.
	extract := t.TempDir()
	rel, err := filepath.Rel(extract, archive.TarPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("tar", "-xzf", filepath.ToSlash(rel))
	cmd.Dir = extract
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar extract: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(extract, filepath.Base(path), "untracked.txt")); err != nil {
		t.Fatalf("tarball did not preserve untracked content: %v", err)
	}
}

func TestDo_FailureReturnsZeroArchive(t *testing.T) {
	repoRoot, path, _, id := testWorktree(t)
	archive, err := DoIn(context.Background(), repoRoot, path, "does-not-exist", filepath.Join(t.TempDir(), "archive"), id)
	if err == nil {
		t.Fatal("expected bundle failure")
	}
	if archive != (Archive{}) {
		t.Fatalf("failed DoIn must return zero archive, got %+v", archive)
	}
}

func TestDoIn_RelativeArchiveRootUsesRepoRoot_W11(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	archive, err := DoIn(context.Background(), repoRoot, path, branch, ".peerrobots/archive", id)
	if err != nil {
		t.Fatalf("DoIn: %v", err)
	}
	wantRoot := filepath.Join(repoRoot, ".peerrobots", "archive")
	for _, artifact := range []string{archive.TarPath, archive.ManifestPath} {
		if filepath.Dir(artifact) != wantRoot {
			t.Fatalf("artifact root = %s, want %s", filepath.Dir(artifact), wantRoot)
		}
		if _, err := os.Stat(artifact); err != nil {
			t.Fatalf("artifact %s missing: %v", artifact, err)
		}
	}
	if _, err := os.Stat(filepath.Join(path, ".peerrobots", "archive")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive should not resolve relative to worktree, stat err=%v", err)
	}
}

func TestDefaultRoot_IsRelative_W13(t *testing.T) {
	if filepath.IsAbs(DefaultRoot) {
		t.Fatalf("DefaultRoot must be a repo-relative path (so hire worktrees nest inside the repo and npx jest's upward node_modules resolution keeps working), got absolute path %q", DefaultRoot)
	}
}

func TestRemove_BranchSurvives(t *testing.T) {
	repoRoot, path, branch, id := testWorktree(t)
	commitInTestWorktree(t, path, "committed.txt")
	_ = id
	if err := Remove(context.Background(), repoRoot, path, RemoveOptions{}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree checkout should be gone, stat err=%v", err)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "branch", "--list", branch)); got == "" {
		t.Fatalf("branch %s must survive Remove (this is the whole point of the bead)", branch)
	}
	out := gitRun(t, repoRoot, "rev-list", "--count", "HEAD.."+branch)
	if strings.TrimSpace(out) != "1" {
		t.Fatalf("expected 1 commit ahead of HEAD surviving on %s, got %q", branch, out)
	}
}

func TestRemove_AlreadyGone(t *testing.T) {
	repoRoot, path, _, _ := testWorktree(t)
	if err := Remove(context.Background(), repoRoot, path, RemoveOptions{}); err != nil {
		t.Fatalf("first Remove: %v", err)
	}
	if err := Remove(context.Background(), repoRoot, path, RemoveOptions{}); err != nil {
		t.Fatalf("second Remove on an already-gone path must be a no-op success, got: %v", err)
	}
}

func TestRemove_DirtyRequiresForce(t *testing.T) {
	repoRoot, path, branch, _ := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "dirty.txt"), "uncommitted\n")

	if err := Remove(context.Background(), repoRoot, path, RemoveOptions{}); err == nil {
		t.Fatalf("expected dirty worktree removal to fail without Force")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("worktree should remain after refused dirty removal: %v", err)
	}

	if err := Remove(context.Background(), repoRoot, path, RemoveOptions{Force: true}); err != nil {
		t.Fatalf("Remove with Force on dirty worktree: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree should be gone after forced removal, stat err=%v", err)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "branch", "--list", branch)); got == "" {
		t.Fatalf("branch %s must survive a forced dirty removal", branch)
	}
}

func TestRemove_LockedRefusesWithoutOpt(t *testing.T) {
	repoRoot, path, branch, _ := testWorktree(t)
	gitRun(t, repoRoot, "worktree", "lock", path)

	err := Remove(context.Background(), repoRoot, path, RemoveOptions{})
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("expected ErrLocked, got %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("worktree should remain after refused locked removal: %v", err)
	}

	if err := Remove(context.Background(), repoRoot, path, RemoveOptions{Locked: true}); err != nil {
		t.Fatalf("Remove with Locked=true: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree should be gone after Locked-approved removal, stat err=%v", err)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "branch", "--list", branch)); got == "" {
		t.Fatalf("branch %s must survive a locked removal", branch)
	}
}

func TestRemove_AlreadyGone_PrunesStaleRegistration(t *testing.T) {
	repoRoot, path, branch, _ := testWorktree(t)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}

	if err := Remove(context.Background(), repoRoot, path, RemoveOptions{}); err != nil {
		t.Fatalf("Remove on an rm -rf'd path: %v", err)
	}

	// Git resolves the macOS temporary directory symlink before printing paths.
	branchLine := "branch refs/heads/" + branch
	if out := gitRun(t, repoRoot, "worktree", "list", "--porcelain"); strings.Contains(out, branchLine) {
		t.Fatalf("stale worktree registration for %s survived Remove:\n%s", branchLine, out)
	}

	newPath := filepath.Join(t.TempDir(), "reclaimed")
	gitRun(t, repoRoot, "worktree", "add", newPath, branch)
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("worktree add for branch %s should have succeeded: %v", branch, err)
	}
}

func commitInTestWorktree(t *testing.T, path, filename string) {
	t.Helper()
	writeTestFile(t, filepath.Join(path, filename), "content\n")
	gitRun(t, path, "add", filename)
	gitRun(t, path, "commit", "-q", "-m", "commit in worktree")
}
