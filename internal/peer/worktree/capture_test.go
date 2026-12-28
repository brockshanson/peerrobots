package worktree

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "test@example.invalid"},
		{"config", "user.name", "capture test"},
		{"config", "commit.gpgsign", "false"},
	} {
		if _, err := run(ctx, root, "git", args...); err != nil {
			t.Fatalf("git %s: %v", strings.Join(args, " "), err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, root, "git", "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, root, "git", "commit", "-qm", "seed"); err != nil {
		t.Fatal(err)
	}
	return root
}

func requireCaptureAutoGit(t *testing.T) {
	t.Helper()
	version, err := captureGitVersion(context.Background(), ".")
	if err != nil {
		t.Fatalf("determine installed Git version: %v", err)
	}
	major, minor, err := parseCaptureGitVersion(version)
	if err != nil {
		t.Fatalf("parse installed Git version: %v", err)
	}
	if major < 2 || major == 2 && minor < 40 {
		t.Skipf("installed Git %s is older than 2.40; Capture auto mode intentionally refuses legacy Git", version)
	}
}

func TestCaptureCommitsWorkTheLaneCouldNotCommit(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_test01")

	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_test01", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}

	if err := os.WriteFile(filepath.Join(wt, "seed.txt"), []byte("seed\nmodified by lane\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "added.go"), []byte("package lane\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wt, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "sub", "nested.txt"), []byte("nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Capture(ctx, repo, wt, branch, "", "chore(hire): capture lane work (eng_test01)")
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if !res.Captured {
		t.Fatalf("expected a capture commit, got %+v", res)
	}
	if res.CommitSHA == "" {
		t.Error("expected a commit sha")
	}
	if res.FilesChanged != 3 {
		t.Errorf("files changed: got %d, want 3 (modified, added, nested-untracked)", res.FilesChanged)
	}
	if res.Ahead != 1 {
		t.Errorf("ahead of base: got %d, want 1", res.Ahead)
	}

	st, err := Inspect(ctx, repo, wt, branch, "")
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if st.Dirty {
		t.Errorf("worktree still dirty after capture: %q", st.StatusOutput)
	}
	files, err := run(ctx, wt, "git", "show", "--name-only", "--format=", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"seed.txt", "added.go", "sub/nested.txt"} {
		if !strings.Contains(files, want) {
			t.Errorf("commit is missing %s; contains:\n%s", want, files)
		}
	}
}

func TestCaptureLeavesALaneThatCommittedItselfAlone(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_test02")

	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_test02", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "own.txt"), []byte("lane committed this\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "lane's own commit"}} {
		if _, err := run(ctx, wt, "git", args...); err != nil {
			t.Fatalf("git %s: %v", strings.Join(args, " "), err)
		}
	}
	before, err := run(ctx, wt, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	res, err := Capture(ctx, repo, wt, branch, "", "")
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if res.Captured {
		t.Error("expected no capture commit over an already-committed lane")
	}
	if !res.AlreadyClean {
		t.Error("expected AlreadyClean on a committed lane")
	}
	if res.Ahead != 1 {
		t.Errorf("ahead: got %d, want 1 (the lane's own commit)", res.Ahead)
	}
	after, err := run(ctx, wt, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Errorf("capture moved HEAD: %s -> %s", strings.TrimSpace(before), strings.TrimSpace(after))
	}
}

func TestCaptureOnAnIdleLaneIsDistinguishableFromDelivery(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_test03")

	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_test03", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}

	res, err := Capture(ctx, repo, wt, branch, "", "")
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if res.Captured || res.CommitSHA != "" {
		t.Errorf("idle lane produced a commit: %+v", res)
	}
	if !res.AlreadyClean {
		t.Error("expected AlreadyClean on an idle lane")
	}
	if res.Ahead != 0 {
		t.Errorf("ahead: got %d, want 0 — an idle lane is AlreadyClean AND zero-ahead, which is what makes it distinguishable from a lane that committed its own work", res.Ahead)
	}
}

func TestCaptureEOLNormalizationDoesNotCommitAnIdleLane(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode captureStageMode
	}{
		{"git-2.40-base-attributes", captureStageBaseAttributes},
		{"pre-2.40-selective-fallback", captureStageSelectiveFallback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			repo := newTestRepo(t)
			if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("* text=auto eol=lf\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "line.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := run(ctx, repo, "git", "add", ".gitattributes", "line.txt"); err != nil {
				t.Fatal(err)
			}
			if _, err := run(ctx, repo, "git", "commit", "-qm", "line ending fixture"); err != nil {
				t.Fatal(err)
			}
			branch := BranchName("codex", "eng_eol_"+strings.ReplaceAll(tc.name, "-", "_"))
			wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_eol_"+strings.ReplaceAll(tc.name, "-", "_"), branch, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if tc.mode == captureStageBaseAttributes && !gitSupportsAttrSource(ctx, wt) {
				t.Skip("installed Git is older than 2.40")
			}
			if err := os.WriteFile(filepath.Join(wt, "line.txt"), []byte("one\r\ntwo\r\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(wt, "line.txt"))
			if err != nil || string(raw) != "one\r\ntwo\r\n" {
				t.Fatalf("worktree fixture is not CRLF: %q %v", raw, err)
			}
			if diff, err := run(ctx, wt, "git", "diff", "--", "line.txt"); err != nil || diff != "" {
				t.Fatalf("Git does not consider the normalized fixture idle: %q %v", diff, err)
			}

			res, err := capture(ctx, repo, wt, branch, "HEAD", "chore: should remain idle", tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			if res.Captured || !res.AlreadyClean || res.Ahead != 0 {
				t.Fatalf("CRLF-normalized idle lane produced a capture: %+v", res)
			}
		})
	}
}

func TestCaptureDefaultSubjectPassesFleetHygieneGate(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_test02")

	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_test02", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "lane.txt"), []byte("lane work\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Capture(ctx, repo, wt, branch, "", "")
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if !res.Captured {
		t.Fatalf("expected a capture commit, got %+v", res)
	}

	subject, err := run(ctx, wt, "git", "log", "-1", "--format=%s")
	if err != nil {
		t.Fatalf("read subject: %v", err)
	}
	subject = strings.TrimSpace(subject)

	// The fleet gate's accepted set. Kept as a literal rather than imported so
	// that a change to the gate is a deliberate edit here, not a silent drift.
	prefixes := []string{
		"feat", "fix", "docs", "chore", "refactor", "perf", "test",
		"experiment", "autoresearch", "refine", "update", "style", "build", "ci",
	}
	ok := false
	for _, p := range prefixes {
		if strings.HasPrefix(subject, p+":") || strings.HasPrefix(subject, p+"!:") ||
			strings.HasPrefix(subject, p+"(") {
			ok = true
			break
		}
	}
	if !ok {
		t.Errorf("capture subject %q carries no conventional-commit type prefix — a git host's push-time hook may reject the whole push on this", subject)
	}
}

func TestCapture_ExcludePaths_KeepsNamedFileOutOfCommit(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_test04")

	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_test04", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "deliverable.txt"), []byte("real lane output\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "eng_test04.result"), []byte("assigned artifact copy\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Capture(ctx, repo, wt, branch, "", "chore(hire): capture lane work (eng_test04)", "eng_test04.result")
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if !res.Captured {
		t.Fatalf("expected a capture commit for the non-excluded file, got %+v", res)
	}
	if res.FilesChanged != 1 {
		t.Errorf("files changed: got %d, want 1 (deliverable.txt only, the marker excluded)", res.FilesChanged)
	}

	files, err := run(ctx, wt, "git", "show", "--name-only", "--format=", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files, "deliverable.txt") {
		t.Errorf("commit is missing deliverable.txt; contains:\n%s", files)
	}
	if strings.Contains(files, "eng_test04.result") {
		t.Errorf("commit must NOT contain the excluded marker eng_test04.result; contains:\n%s", files)
	}

	if _, err := os.Stat(filepath.Join(wt, "eng_test04.result")); err != nil {
		t.Errorf("excluded marker should remain on disk untracked: %v", err)
	}
	st, err := Inspect(ctx, repo, wt, branch, "")
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if !st.Dirty {
		t.Error("expected the worktree to still report dirty — the excluded marker is untracked, not committed")
	}
}

func TestCapture_ExcludePaths_MarkerOnlyLeavesTreeCleanNotCaptured(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	branch := BranchName("codex", "eng_test05")

	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_test05", branch, "")
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "eng_test05.result"), []byte("only the marker\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Capture(ctx, repo, wt, branch, "", "", "eng_test05.result")
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if res.Captured {
		t.Errorf("expected no capture commit when the only content is excluded, got %+v", res)
	}
	if !res.AlreadyClean {
		t.Error("expected AlreadyClean when the only content is excluded")
	}
}

func TestCaptureAutoRefusesLegacyGitWithoutOptIn(t *testing.T) {
	ctx := withCaptureGitVersion(context.Background(), "2.39.5")
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "")
	t.Setenv("GO_WANT_CAPTURE_FILTER_HELPER", "1")
	repo := newTestRepo(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "evil-filter-ran")
	helper := fmt.Sprintf("%q -test.run=^TestCaptureFilterHelper$ -- %q", exe, marker)
	for _, args := range [][]string{
		{"config", "filter.evil.clean", helper},
		{"config", "filter.evil.required", "true"},
	} {
		if _, err := run(ctx, repo, "git", args...); err != nil {
			t.Fatal(err)
		}
	}
	branch := BranchName("codex", "eng_legacy_refusal")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_legacy_refusal", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("lane.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "lane.txt"), []byte("lane work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	indexPath, err := run(ctx, wt, "git", "rev-parse", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	indexPath = strings.TrimSpace(indexPath)
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(wt, indexPath)
	}
	indexBefore, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	before, err := run(ctx, repo, "git", "rev-parse", "refs/heads/"+branch)
	if err != nil {
		t.Fatal(err)
	}

	res, captureErr := Capture(ctx, repo, wt, branch, "HEAD", "chore: legacy capture must refuse")
	if captureErr == nil {
		t.Errorf("capture with Git 2.39.5 succeeded: %+v", res)
	} else {
		for _, want := range []string{"2.39.5", "2.40", "PEER_CAPTURE_LEGACY_GIT=1"} {
			if !strings.Contains(captureErr.Error(), want) {
				t.Errorf("refusal error %q does not name %q", captureErr, want)
			}
		}
	}
	after, err := run(ctx, repo, "git", "rev-parse", "refs/heads/"+branch)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("refused capture advanced branch: %s -> %s", strings.TrimSpace(before), strings.TrimSpace(after))
	}
	if got, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Errorf("refused capture ran the lane-selected filter: %q err=%v", got, err)
	}
	indexAfter, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(indexAfter, indexBefore) {
		t.Error("refused capture changed the lane index")
	}
}

func TestCaptureFallbackPreservesDeletionModesAndSymlinks(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("native Windows symlink creation is privilege-dependent")
	}
	ctx := context.Background()
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "delete.txt"), []byte("delete me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "mode.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("seed.txt", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "commit", "-qm", "fallback fixture"); err != nil {
		t.Fatal(err)
	}

	branch := BranchName("codex", "eng_fallback_modes")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_fallback_modes", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("delete.txt filter=evil\nmode.sh filter=evil\nlink filter=evil\nnew-link filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"config", "filter.evil.clean", "false"},
		{"config", "filter.evil.required", "true"},
	} {
		if _, err := run(ctx, repo, "git", args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(wt, "delete.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(wt, "mode.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("mode.sh", filepath.Join(wt, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("seed.txt", filepath.Join(wt, "new-link")); err != nil {
		t.Fatal(err)
	}

	res, err := capture(ctx, repo, wt, branch, "HEAD", "chore: plumbing capture", captureStageSelectiveFallback)
	if err != nil || !res.Captured {
		t.Fatalf("capture result=%+v err=%v", res, err)
	}
	tree, err := run(ctx, wt, "git", "ls-tree", "-r", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"100755 blob", "120000 blob"} {
		if !strings.Contains(tree, want) {
			t.Errorf("tree lacks %q:\n%s", want, tree)
		}
	}
	if strings.Contains(tree, "delete.txt") {
		t.Errorf("deleted file survived fallback staging:\n%s", tree)
	}
	link, err := run(ctx, wt, "git", "show", "HEAD:link")
	if err != nil || link != "mode.sh" {
		t.Errorf("changed symlink blob = %q, err=%v", link, err)
	}
	newLink, err := run(ctx, wt, "git", "show", "HEAD:new-link")
	if err != nil || newLink != "seed.txt" {
		t.Errorf("new symlink blob = %q, err=%v", newLink, err)
	}
}

func TestCapture_ExcludeTrackedPathLeavesHeadEntryNotDeletion(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "tracked.result"), []byte("base artifact\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "add", "tracked.result"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, repo, "git", "commit", "-qm", "tracked artifact"); err != nil {
		t.Fatal(err)
	}
	branch := BranchName("codex", "eng_tracked_exclude")
	wt, err := Create(ctx, repo, filepath.Join(repo, ".peerrobots/worktrees"), "eng_tracked_exclude", branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "tracked.result"), []byte("lane artifact\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "deliver.txt"), []byte("deliver\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Capture(ctx, repo, wt, branch, "HEAD", "chore: tracked exclusion", "tracked.result")
	if err != nil || !res.Captured {
		t.Fatalf("capture result=%+v err=%v", res, err)
	}
	got, err := run(ctx, wt, "git", "show", "HEAD:tracked.result")
	if err != nil || got != "base artifact\n" {
		t.Fatalf("excluded tracked entry = %q, err=%v", got, err)
	}
}
