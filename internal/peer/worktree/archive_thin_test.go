package worktree

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoInSkipsTheBundleWhenAnotherBranchContainsTheTip(t *testing.T) {
	repo, path, branch, id := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "lane.txt"), "lane work\n")
	gitRun(t, path, "add", "lane.txt")
	gitRun(t, path, "commit", "-qm", "lane work")
	gitRun(t, repo, "branch", "integration", branch)
	archive := archivedWorktree(t, repo, path, branch, id)
	tip := strings.TrimSpace(gitRun(t, repo, "rev-parse", branch))
	if archive.BundlePath != "" || archive.ContainedIn != "refs/heads/integration" || archive.ContainedInOID != tip || archive.ArchivedTip != tip {
		t.Fatalf("archive = %+v", archive)
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(archive.TarPath), "*.bundle"))
	if len(matches) != 0 {
		t.Fatalf("a merged lane wrote bundles: %v", matches)
	}
	var manifest ArchiveManifest
	data, err := os.ReadFile(archive.ManifestPath)
	if err != nil || json.Unmarshal(data, &manifest) != nil || manifest.ContainedIn == nil || *manifest.ContainedIn != "refs/heads/integration" || manifest.Bundle != nil || manifest.Tip != tip {
		t.Fatalf("manifest = %s err=%v", data, err)
	}
}

func TestDoInWritesAThinBundleOfOnlyTheUniqueCommits(t *testing.T) {
	repo := gitTestRepo(t)
	random := rand.New(rand.NewSource(1))
	for i := 0; i < 40; i++ {
		blob := make([]byte, 32<<10)
		random.Read(blob)
		writeTestFile(t, filepath.Join(repo, fmt.Sprintf("history-%02d.bin", i)), string(blob))
		gitRun(t, repo, "add", ".")
		gitRun(t, repo, "commit", "-qm", fmt.Sprintf("history %d", i))
	}
	id := "eng_thin_bundle"
	branch := BranchName("codex", id)
	path, err := Create(context.Background(), repo, filepath.Join(t.TempDir(), "worktrees"), id, branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(path, "lane.txt"), "the only unique commit\n")
	gitRun(t, path, "add", "lane.txt")
	gitRun(t, path, "commit", "-qm", "unique lane commit")
	tip := strings.TrimSpace(gitRun(t, repo, "rev-parse", branch))
	archive := archivedWorktree(t, repo, path, branch, id)
	if archive.BundlePath == "" || archive.ContainedIn != "" {
		t.Fatalf("unmerged lane archive = %+v", archive)
	}
	if heads := strings.TrimSpace(gitRun(t, repo, "bundle", "list-heads", archive.BundlePath)); heads != tip+" refs/heads/"+branch {
		t.Fatalf("thin bundle heads = %q", heads)
	}
	full := filepath.Join(t.TempDir(), "full.bundle")
	gitRun(t, repo, "bundle", "create", full, "refs/heads/"+branch)
	thinInfo, _ := os.Stat(archive.BundlePath)
	fullInfo, _ := os.Stat(full)
	if thinInfo.Size()*20 > fullInfo.Size() {
		t.Fatalf("thin bundle %d bytes is not far smaller than the full bundle %d bytes", thinInfo.Size(), fullInfo.Size())
	}
	gitRun(t, repo, "worktree", "remove", "--force", path)
	gitRun(t, repo, "branch", "-D", branch)
	gitRun(t, repo, "bundle", "verify", archive.BundlePath)
	gitRun(t, repo, "fetch", "-q", archive.BundlePath, "refs/heads/"+branch+":refs/heads/restored")
	if got := strings.TrimSpace(gitRun(t, repo, "rev-parse", "refs/heads/restored")); got != tip {
		t.Fatalf("restored tip = %s, want %s", got, tip)
	}
}

func TestDestroyLandedRefusesWhenTheContainingBranchMoved(t *testing.T) {
	repo, path, branch, id := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "lane.txt"), "lane work\n")
	gitRun(t, path, "add", "lane.txt")
	gitRun(t, path, "commit", "-qm", "lane work")
	gitRun(t, repo, "branch", "integration", branch)
	gitRun(t, repo, "branch", "other", branch)
	archive := archivedWorktree(t, repo, path, branch, id)
	if archive.ContainedIn != "refs/heads/integration" {
		t.Fatalf("archive = %+v", archive)
	}
	proof, err := ProveLanded(context.Background(), repo, path, branch, "refs/heads/other")
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "branch", "-f", "integration", "HEAD")
	if err := Destroy(context.Background(), repo, path, branch, "refs/heads/other", DestroyOptions{Archive: archive, Landing: proof}); err == nil {
		t.Fatal("destroy accepted custody from a containing branch that moved away")
	}
	assertWorktreeIntact(t, repo, path, branch)
}

func TestDoInBundlesALaneReachableOnlyThroughASymbolicAlias(t *testing.T) {
	repo, path, branch, id := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "lane.txt"), "lane work\n")
	gitRun(t, path, "add", "lane.txt")
	gitRun(t, path, "commit", "-qm", "lane work")
	gitRun(t, repo, "symbolic-ref", "refs/heads/integration", "refs/heads/"+branch)
	tip := strings.TrimSpace(gitRun(t, repo, "rev-parse", branch))
	archive := archivedWorktree(t, repo, path, branch, id)
	if archive.ContainedIn != "" || archive.BundlePath == "" {
		t.Fatalf("a symbolic alias of the lane was taken as custody: %+v", archive)
	}
	if heads := strings.TrimSpace(gitRun(t, repo, "bundle", "list-heads", archive.BundlePath)); heads != tip+" refs/heads/"+branch {
		t.Fatalf("bundle heads = %q", heads)
	}
}

func TestVerifyArchiveManifestRefusesATruncatedManifest(t *testing.T) {
	repo, path, branch, id := testWorktree(t)
	archive := archivedWorktree(t, repo, path, branch, id)
	if _, err := VerifyArchiveManifest(context.Background(), repo, archive.ManifestPath); err != nil {
		t.Fatalf("a complete manifest did not verify: %v", err)
	}
	if err := os.WriteFile(archive.ManifestPath, []byte("{\"branch\":"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyArchiveManifest(context.Background(), repo, archive.ManifestPath); err == nil {
		t.Fatal("a truncated manifest verified")
	}
}

func TestBundlePrerequisitePinsUseOneRefSnapshot(t *testing.T) {
	repo := gitTestRepo(t)
	base := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	gitRun(t, repo, "checkout", "-q", "-b", "integration")
	writeTestFile(t, filepath.Join(repo, "p1.txt"), "p1\n")
	gitRun(t, repo, "add", "p1.txt")
	gitRun(t, repo, "commit", "-qm", "p1")
	x := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	gitRun(t, repo, "checkout", "-q", "-b", "side", base)
	writeTestFile(t, filepath.Join(repo, "p2.txt"), "p2\n")
	gitRun(t, repo, "add", "p2.txt")
	gitRun(t, repo, "commit", "-qm", "p2")
	y0 := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	gitRun(t, repo, "checkout", "-q", "-b", "hire/lane", x)
	gitRun(t, repo, "merge", "-q", "--no-edit", y0)
	bundle := filepath.Join(t.TempDir(), "lane.bundle")
	gitRun(t, repo, "bundle", "create", bundle, "refs/heads/hire/lane", "^"+x, "^"+y0)
	tree := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD^{tree}"))
	both := strings.TrimSpace(gitRun(t, repo, "commit-tree", tree, "-p", x, "-p", y0, "-m", "holds both"))
	gitRun(t, repo, "checkout", "-q", "--detach")
	gitRun(t, repo, "branch", "-D", "side")
	pinCheckHook = func(index int) {
		if index == 0 {
			gitRun(t, repo, "update-ref", "refs/heads/integration", both, x)
		}
	}
	t.Cleanup(func() { pinCheckHook = nil })
	if pins, err := BundlePrerequisitePins(context.Background(), repo, bundle); err == nil {
		t.Fatalf("pins %v mixed two observations of one ref: the snapshot held only %s", pins, x)
	}
}

func TestDestroyLandedVerifiesThinBundlePrerequisitePins(t *testing.T) {
	repo, path, branch, id := testWorktree(t)
	first := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	gitRun(t, repo, "branch", "integration")
	integration := filepath.Join(t.TempDir(), "integration")
	gitRun(t, repo, "worktree", "add", "-q", integration, "integration")
	writeTestFile(t, filepath.Join(integration, "p.txt"), "p\n")
	gitRun(t, integration, "add", "p.txt")
	gitRun(t, integration, "commit", "-qm", "p")
	p := strings.TrimSpace(gitRun(t, integration, "rev-parse", "HEAD"))
	gitRun(t, repo, "worktree", "remove", integration)
	gitRun(t, path, "reset", "-q", "--hard", p)
	writeTestFile(t, filepath.Join(path, "lane.txt"), "lane\n")
	gitRun(t, path, "add", "lane.txt")
	gitRun(t, path, "commit", "-qm", "lane")
	tip := strings.TrimSpace(gitRun(t, path, "rev-parse", "HEAD"))
	writeTestFile(t, filepath.Join(repo, "p.txt"), "p\n")
	writeTestFile(t, filepath.Join(repo, "lane.txt"), "lane\n")
	gitRun(t, repo, "add", "p.txt", "lane.txt")
	gitRun(t, repo, "commit", "-qm", "copy the lane's content")
	archive := archivedWorktree(t, repo, path, branch, id)
	if archive.BundlePath == "" {
		t.Fatalf("expected a thin bundle: %+v", archive)
	}
	proof, err := ProveLanded(context.Background(), repo, path, branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	landedPinnedHook = func() { gitRun(t, repo, "update-ref", "refs/heads/integration", first, p) }
	t.Cleanup(func() { landedPinnedHook = nil })
	if err := Destroy(context.Background(), repo, path, branch, "HEAD", DestroyOptions{Archive: archive, Landing: proof}); err == nil {
		t.Fatal("destroy deleted the lane after its bundle prerequisite lost its branch")
	}
	if got := strings.TrimSpace(gitRun(t, repo, "rev-parse", "refs/heads/"+branch)); got != tip {
		t.Fatalf("lane = %s, want it kept at %s", got, tip)
	}
}

func TestDestroyLandedWithAThinBundleAgainstHEAD(t *testing.T) {
	_, path, branch, proof, archive := landedFixture(t)
	if archive.BundlePath == "" {
		t.Fatalf("expected a thin bundle: %+v", archive)
	}
	root, err := primaryRootChecked(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Destroy(context.Background(), root, path, branch, "HEAD", DestroyOptions{Archive: archive, Landing: proof}); err != nil {
		t.Fatalf("a landed lane with a thin bundle could not be destroyed against HEAD: %v", err)
	}
}

func TestDestroyLandedRefusesAnABAMoveOfTheContainingBase(t *testing.T) {
	repo, path, branch, id := testWorktree(t)
	main := strings.TrimSpace(gitRun(t, repo, "symbolic-ref", "HEAD"))
	writeTestFile(t, filepath.Join(path, "lane.txt"), "lane\n")
	gitRun(t, path, "add", "lane.txt")
	gitRun(t, path, "commit", "-qm", "lane")
	tip := strings.TrimSpace(gitRun(t, path, "rev-parse", "HEAD"))
	writeTestFile(t, filepath.Join(repo, "lane.txt"), "lane\n")
	gitRun(t, repo, "add", "lane.txt")
	gitRun(t, repo, "commit", "-qm", "copy the lane's content without its commit")
	b := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(gitRun(t, repo, "rev-parse", b+"^{tree}"))
	a := strings.TrimSpace(gitRun(t, repo, "commit-tree", tree, "-p", b, "-p", tip, "-m", "contains the lane"))
	proof, err := ProveLanded(context.Background(), repo, path, branch, main)
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "update-ref", main, a, b)
	archive := archivedWorktree(t, repo, path, branch, id)
	if archive.BundlePath != "" || archive.ContainedIn != main || archive.ContainedInOID != a {
		t.Fatalf("archive = %+v, want no bundle and %s@%s", archive, main, a)
	}
	gitRun(t, repo, "update-ref", main, b, a)
	if err := Destroy(context.Background(), repo, path, branch, main, DestroyOptions{Archive: archive, Landing: proof}); err == nil {
		t.Fatal("destroy deleted the lane after its only containing OID left the base")
	}
	if got := strings.TrimSpace(gitRun(t, repo, "rev-parse", "refs/heads/"+branch)); got != tip {
		t.Fatalf("lane = %s, want it kept at %s", got, tip)
	}
}
