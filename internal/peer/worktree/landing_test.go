package worktree

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func landedFixture(t *testing.T) (string, string, string, *LandingProof, Archive) {
	t.Helper()
	repo, path, branch, id := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "landed.txt"), "lane result\n")
	gitRun(t, path, "add", "landed.txt")
	gitRun(t, path, "commit", "-qm", "lane change")
	writeTestFile(t, filepath.Join(repo, "landed.txt"), "lane result\n")
	writeTestFile(t, filepath.Join(repo, "extra.txt"), "coalesced extra\n")
	gitRun(t, repo, "add", "landed.txt", "extra.txt")
	gitRun(t, repo, "commit", "-qm", "coalesced copy")
	proof, err := ProveLanded(context.Background(), repo, path, branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	archive := archivedWorktree(t, repo, path, branch, id)
	return repo, path, branch, proof, archive
}

func TestDestroyLandedRejectsChangedCustody(t *testing.T) {
	for _, mode := range []string{"branch-advanced", "base-advanced", "base-head-switched", "lane-head-detached", "tracked-dirt", "untracked-dirt", "head-lock", "branch-lock", "base-lock", "bundle-tamper", "tar-tamper", "wrong-input"} {
		t.Run(mode, func(t *testing.T) {
			repo, path, branch, proof, archive := landedFixture(t)
			var foreignLock string
			switch mode {
			case "branch-advanced":
				gitRun(t, path, "commit", "--allow-empty", "-qm", "new lane commit")
			case "base-advanced":
				gitRun(t, repo, "commit", "--allow-empty", "-qm", "new base commit")
			case "base-head-switched":
				gitRun(t, repo, "checkout", "-qb", "other-base-head")
			case "lane-head-detached":
				gitRun(t, path, "checkout", "--detach")
			case "tracked-dirt":
				writeTestFile(t, filepath.Join(path, "landed.txt"), "changed after archive\n")
			case "untracked-dirt":
				writeTestFile(t, filepath.Join(path, "untracked.txt"), "not archived\n")
			case "head-lock", "branch-lock", "base-lock":
				where := path
				ref := "HEAD.lock"
				if mode == "branch-lock" {
					where = repo
					ref = "refs/heads/" + branch + ".lock"
				}
				if mode == "base-lock" {
					where = repo
				}
				foreignLock = strings.TrimSpace(gitRun(t, where, "rev-parse", "--git-path", ref))
				if !filepath.IsAbs(foreignLock) {
					foreignLock = filepath.Join(where, foreignLock)
				}
				if err := os.MkdirAll(filepath.Dir(foreignLock), 0700); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, foreignLock, "foreign lock owner\n")
			case "bundle-tamper":
				writeTestFile(t, archive.BundlePath, "tampered bundle\n")
			case "tar-tamper":
				writeTestFile(t, archive.TarPath, "tampered tar\n")
			case "wrong-input":
				proof.base = "other-target"
			}
			if err := Destroy(context.Background(), repo, path, branch, "HEAD", DestroyOptions{Archive: archive, Landing: proof}); err == nil {
				t.Fatal("changed custody permitted deletion")
			}
			assertWorktreeIntact(t, repo, path, branch)
			if foreignLock != "" {
				if got, err := os.ReadFile(foreignLock); err != nil || string(got) != "foreign lock owner\n" {
					t.Fatalf("foreign lock changed: %q err=%v", got, err)
				}
			}
			if mode != "head-lock" {
				ownLock := strings.TrimSpace(gitRun(t, path, "rev-parse", "--git-path", "HEAD.lock"))
				if !filepath.IsAbs(ownLock) {
					ownLock = filepath.Join(path, ownLock)
				}
				if _, err := os.Stat(ownLock); !os.IsNotExist(err) {
					t.Fatalf("own HEAD lock leaked: %v", err)
				}
			}
		})
	}
}

func TestDestroyLandedRejectsArchiveForOlderTip(t *testing.T) {
	repo, path, branch, id := testWorktree(t)
	writeTestFile(t, filepath.Join(path, "first.txt"), "first lane work\n")
	gitRun(t, path, "add", "first.txt")
	gitRun(t, path, "commit", "-qm", "first lane commit")
	writeTestFile(t, filepath.Join(repo, "first.txt"), "first lane work\n")
	gitRun(t, repo, "add", "first.txt")
	gitRun(t, repo, "commit", "-qm", "copy first lane work")
	older := archivedWorktree(t, repo, path, branch, id)
	writeTestFile(t, filepath.Join(path, "landed.txt"), "new lane work\n")
	gitRun(t, path, "add", "landed.txt")
	gitRun(t, path, "commit", "-qm", "new lane commit")
	writeTestFile(t, filepath.Join(repo, "landed.txt"), "new lane work\n")
	gitRun(t, repo, "add", "landed.txt")
	gitRun(t, repo, "commit", "-qm", "copy new work")
	proof, err := ProveLanded(context.Background(), repo, path, branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := Destroy(context.Background(), repo, path, branch, "HEAD", DestroyOptions{Archive: older, Landing: proof}); err == nil || !strings.Contains(err.Error(), "proved branch tip") {
		t.Fatalf("older bundle accepted: %v", err)
	}
	assertWorktreeIntact(t, repo, path, branch)
}

func TestLandedTransactionLocksRefsAndAbortsRemovalFailure(t *testing.T) {
	repo, path, branch, proof, archive := landedFixture(t)
	calls := 0
	err := destroyLanded(context.Background(), path, branch, "HEAD", archive, proof, func(ctx context.Context, root string) error {
		calls++
		try := func(where string, args ...string) {
			cmd := exec.CommandContext(ctx, "git", args...)
			cmd.Dir = where
			if out, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("concurrent writer passed %v output=%s", args, out)
			}
		}
		try(root, "update-ref", proof.branchRef, proof.baseOID, proof.branchOID)
		try(root, "update-ref", "HEAD", proof.branchOID, proof.baseRefOID)
		// A checkout may alter files before its HEAD write fails. The failed
		// removal path must keep that dirt and abort conditional ref deletion.
		try(path, "checkout", "--detach", proof.baseOID)
		return fmt.Errorf("fixture removal refused")
	})
	if err == nil || calls != 1 || !strings.Contains(err.Error(), "fixture removal refused") {
		t.Fatalf("removal failure=%v calls=%d", err, calls)
	}
	assertWorktreeIntact(t, repo, path, branch)
	if got := strings.TrimSpace(gitRun(t, repo, "rev-parse", proof.branchRef)); got != proof.branchOID {
		t.Fatal("branch changed despite aborted transaction")
	}
	if got := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD")); got != proof.baseRefOID {
		t.Fatal("base changed despite aborted transaction")
	}
	gitRun(t, repo, "update-ref", proof.branchRef, proof.baseOID, proof.branchOID)
	gitRun(t, repo, "update-ref", proof.branchRef, proof.branchOID, proof.baseOID)
	gitRun(t, repo, "update-ref", "HEAD", proof.branchOID, proof.baseRefOID)
	gitRun(t, repo, "update-ref", "HEAD", proof.baseRefOID, proof.branchOID)
	gitRun(t, path, "checkout", "--detach", proof.branchOID)
}

func TestLandingProofRefusesAmbiguousForks(t *testing.T) {
	repo, path, branch, _ := testWorktree(t)
	fork := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD^{tree}"))
	commit := func(message string, parents ...string) string {
		args := []string{"commit-tree", tree, "-m", message}
		for _, parent := range parents {
			args = append(args, "-p", parent)
		}
		return strings.TrimSpace(gitRun(t, repo, args...))
	}
	a := commit("a", fork)
	b := commit("b", fork)
	lane := commit("lane merge", a, b)
	base := commit("base merge", b, a)
	gitRun(t, repo, "update-ref", "refs/heads/"+branch, lane)
	gitRun(t, repo, "update-ref", "HEAD", base)
	if forks := strings.Fields(gitRun(t, repo, "merge-base", "--all", base, lane)); len(forks) != 2 {
		t.Fatalf("fixture forks=%v", forks)
	}
	if _, err := ProveLanded(context.Background(), repo, path, branch, "HEAD"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("ambiguous proof=%v", err)
	}
	assertWorktreeIntact(t, repo, path, branch)
}

func TestLandedTransactionCancellationAbortsAndReleasesLocks(t *testing.T) {
	repo, path, branch, proof, archive := landedFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	err := destroyLanded(ctx, path, branch, "HEAD", archive, proof, func(context.Context, string) error {
		calls++
		cancel()
		return fmt.Errorf("fixture canceled before removal")
	})
	if err == nil || calls != 1 {
		t.Fatalf("cancellation=%v calls=%d", err, calls)
	}
	assertWorktreeIntact(t, repo, path, branch)
	gitRun(t, repo, "update-ref", proof.branchRef, proof.baseOID, proof.branchOID)
	gitRun(t, repo, "update-ref", proof.branchRef, proof.branchOID, proof.baseOID)
	gitRun(t, repo, "update-ref", "HEAD", proof.branchOID, proof.baseRefOID)
	gitRun(t, repo, "update-ref", "HEAD", proof.baseRefOID, proof.branchOID)
	gitRun(t, path, "checkout", "--detach", proof.branchOID)
}

func TestLandedFinalGateRejectsHiddenIndexDirt(t *testing.T) {
	for _, flag := range []string{"assume-unchanged", "skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			repo, path, branch, proof, archive := landedFixture(t)
			gitRun(t, path, "update-index", "--"+flag, "landed.txt")
			writeTestFile(t, filepath.Join(path, "landed.txt"), "hidden local work\n")
			if got := gitRun(t, path, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none"); got != "" {
				t.Fatalf("index control did not hide work: %q", got)
			}
			if _, err := Inspect(context.Background(), repo, path, branch, "HEAD"); err == nil {
				t.Fatal("Inspect accepted hiding index flags")
			}
			calls := 0
			err := destroyLanded(context.Background(), path, branch, "HEAD", archive, proof, func(context.Context, string) error { calls++; return nil })
			if err == nil || calls != 0 {
				t.Fatalf("final gate error=%v removals=%d", err, calls)
			}
			assertWorktreeIntact(t, repo, path, branch)
			if got, err := os.ReadFile(filepath.Join(path, "landed.txt")); err != nil || string(got) != "hidden local work\n" {
				t.Fatalf("hidden bytes lost: %q %v", got, err)
			}
		})
	}
}

func TestAuthoritativeStatusCommandErrorsRefuse(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"ls-files", "status"} {
		t.Run(command, func(t *testing.T) {
			repo, path, branch, proof, archive := landedFixture(t)
			bin := t.TempDir()
			fakecli.Install(t, bin, "git", fakecli.Config{PassThrough: realGit, Responses: []fakecli.Response{{ArgContains: command, ExitCode: 71}}})
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if _, err := Inspect(context.Background(), repo, path, branch, "HEAD"); err == nil {
				t.Fatal("Inspect swallowed prerequisite failure")
			}
			calls := 0
			err := destroyLanded(context.Background(), path, branch, "HEAD", archive, proof, func(context.Context, string) error { calls++; return nil })
			if err == nil || calls != 0 {
				t.Fatalf("final prerequisite failure=%v removals=%d", err, calls)
			}
			assertWorktreeIntact(t, repo, path, branch)
		})
	}
}

func TestLandingRawPathsAndTypeChanges(t *testing.T) {
	for _, mode := range []string{"raw-path", "deleted", "file-to-directory", "directory-to-file", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			repo, path, branch, _ := testWorktree(t)
			name := "odd\tpath\n "
			if mode == "raw-path" && runtime.GOOS == "windows" {
				name = "odd path [raw]"
			}
			if mode != "raw-path" {
				name = "changed"
			}
			for _, dir := range []string{repo, path} {
				if mode == "directory-to-file" {
					if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
						t.Fatal(err)
					}
					writeTestFile(t, filepath.Join(dir, name, "child"), "before\n")
				} else {
					writeTestFile(t, filepath.Join(dir, name), "before\n")
				}
			}
			gitRun(t, repo, "add", "-A")
			gitRun(t, repo, "commit", "-qm", "fork path")
			if err := os.RemoveAll(filepath.Join(path, name)); err != nil {
				t.Fatal(err)
			}
			gitRun(t, path, "merge", "--ff-only", strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD")))
			change := func(dir string) {
				if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
				switch mode {
				case "deleted":
				case "file-to-directory":
					if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
						t.Fatal(err)
					}
					writeTestFile(t, filepath.Join(dir, name, "child"), "after\n")
				case "symlink":
					requireWorktreeSymlink(t, "destination", filepath.Join(dir, name))
				default:
					writeTestFile(t, filepath.Join(dir, name), "after\n")
				}
			}
			change(path)
			gitRun(t, path, "add", "-A")
			gitRun(t, path, "commit", "-qm", "lane paths")
			if _, err := ProveLanded(context.Background(), repo, path, branch, "HEAD"); err == nil {
				t.Fatal("unlanded raw path accepted")
			}
			change(repo)
			writeTestFile(t, filepath.Join(repo, "extra"), "coalesced\n")
			gitRun(t, repo, "add", "-A")
			gitRun(t, repo, "commit", "-qm", "copy paths")
			if _, err := ProveLanded(context.Background(), repo, path, branch, "HEAD"); err != nil {
				t.Fatalf("exact copy refused: %v", err)
			}
		})
	}
}

func TestLandingTreeParsesControlPathFromNULRecord(t *testing.T) {
	bin := t.TempDir()
	fakecli.Install(t, bin, "git", fakecli.Config{Stdout: "100644 blob 0123456789012345678901234567890123456789\todd\tpath\n \x00"})
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, err := landingTree(context.Background(), t.TempDir(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	const path = "odd\tpath\n "
	const meta = "100644 blob 0123456789012345678901234567890123456789"
	if len(got) != 1 || got[path] != meta {
		t.Fatalf("raw NUL tree = %#v, want path %q with metadata %q", got, path, meta)
	}
}

func TestAuthoritativeStatusIncludesHiddenUntrackedAndSubmoduleDirt(t *testing.T) {
	for _, mode := range []string{"untracked", "submodule"} {
		t.Run(mode, func(t *testing.T) {
			repo, path, branch, proof, archive := landedFixture(t)
			if mode == "untracked" {
				gitRun(t, repo, "config", "status.showUntrackedFiles", "no")
				writeTestFile(t, filepath.Join(path, "untracked"), "untracked local bytes\n")
			} else {
				sub := gitTestRepo(t)
				gitRun(t, path, "-c", "protocol.file.allow=always", "submodule", "add", sub, "module")
				gitRun(t, path, "config", "-f", ".gitmodules", "submodule.module.ignore", "all")
				gitRun(t, path, "add", "-A")
				gitRun(t, path, "commit", "-qm", "local submodule")
				gitRun(t, repo, "cherry-pick", branch)
				gitRun(t, repo, "config", "diff.ignoreSubmodules", "all")
				var err error
				proof, err = ProveLanded(context.Background(), repo, path, branch, "HEAD")
				if err != nil {
					t.Fatal(err)
				}
				archive = archivedWorktree(t, repo, path, branch, "submodule-fixture")
				writeTestFile(t, filepath.Join(path, "module", "README.md"), "submodule local bytes\n")
				writeTestFile(t, filepath.Join(path, "module", "untracked"), "submodule untracked bytes\n")
			}
			if out := gitRun(t, path, "status", "--porcelain"); out != "" {
				t.Fatalf("default status control did not hide dirt: %q", out)
			}
			st, err := Inspect(context.Background(), repo, path, branch, "HEAD")
			if err != nil || !st.Dirty {
				t.Fatalf("authoritative status=%+v err=%v", st, err)
			}
			calls := 0
			err = destroyLanded(context.Background(), path, branch, "HEAD", archive, proof, func(context.Context, string) error { calls++; return nil })
			if err == nil || calls != 0 {
				t.Fatalf("final dirt gate err=%v removals=%d", err, calls)
			}
			assertWorktreeIntact(t, repo, path, branch)
		})
	}
}
