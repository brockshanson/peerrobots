package reaper_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func pruneCommit(t *testing.T, path, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(path, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, path, "add", name)
	gitRun(t, path, "commit", "-q", "-m", "add "+name)
}

func pruneReap(t *testing.T, repoRoot, worktreeRoot, registryRoot string, dryRun, force bool) *reaper.WorktreeReapResult {
	t.Helper()
	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot: repoRoot, WorktreeRoot: worktreeRoot, RegistryRoot: registryRoot,
		ArchiveRoot: filepath.Join(filepath.Dir(registryRoot), "archive-"+filepath.Base(registryRoot)),
		DryRun:      dryRun, Force: force,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("entries = %+v", result.Entries)
	}
	return result
}

func TestReapPruneVerdicts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   registry.State
		setup   func(t *testing.T, repoRoot, registryRoot, id, path, branch string)
		force   bool
		outcome reaper.WorktreeReapOutcome
		code    string
	}{
		{name: "merged into another local branch", state: registry.StateIdle, setup: func(t *testing.T, repoRoot, _, _, path, branch string) {
			pruneCommit(t, path, "work.txt")
			gitRun(t, repoRoot, "branch", "integration", branch)
		}, outcome: reaper.WorktreeReapRemoved, code: "merged"},
		{name: "abandoned with no commits", state: registry.StateError, outcome: reaper.WorktreeReapRemoved, code: "no_commits"},
		{name: "unmerged kept", state: registry.StateIdle, setup: func(t *testing.T, _, _, _, path, _ string) {
			pruneCommit(t, path, "work.txt")
		}, outcome: reaper.WorktreeReapPreserved, code: "unmerged"},
		{name: "unmerged forced", state: registry.StateIdle, force: true, setup: func(t *testing.T, _, _, _, path, _ string) {
			pruneCommit(t, path, "work.txt")
		}, outcome: reaper.WorktreeReapRemoved, code: "forced_unmerged"},
		{name: "dirty kept even with force", state: registry.StateIdle, force: true, setup: func(t *testing.T, _, _, _, path, _ string) {
			if err := os.WriteFile(filepath.Join(path, "scratch.txt"), []byte("mine\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, outcome: reaper.WorktreeReapPreserved, code: "dirty"},
		{name: "live skipped", state: registry.StateInvoking, force: true, setup: func(t *testing.T, _, registryRoot, id, _, _ string) {
			host, _ := os.Hostname()
			writeReapTestLease(t, registryRoot, id, host, os.Getpid(), time.Now().Add(time.Hour))
		}, outcome: reaper.WorktreeReapSkipped, code: "live"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot, worktreeRoot, registryRoot, id, path, branch := reapTestFixture(t, tc.state, "bounded")
			if tc.setup != nil {
				tc.setup(t, repoRoot, registryRoot, id, path, branch)
			}
			tip := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", branch))
			result := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, tc.force)
			e := result.Entries[0]
			if e.Outcome != tc.outcome || e.Code != tc.code || e.SizeBytes <= 0 || e.Path != path {
				t.Fatalf("entry = %+v", e)
			}
			_, statErr := os.Stat(path)
			branchLeft := strings.TrimSpace(gitRun(t, repoRoot, "branch", "--list", branch))
			if tc.outcome == reaper.WorktreeReapRemoved {
				if !os.IsNotExist(statErr) || branchLeft != "" || result.ReclaimedBytes != e.SizeBytes {
					t.Fatalf("removed entry left state: stat=%v branch=%q reclaimed=%d", statErr, branchLeft, result.ReclaimedBytes)
				}
				if e.Archive == nil || (e.Archive.BundlePath == "") != (tc.code != "forced_unmerged") {
					t.Fatalf("removed %s entry archive = %+v: only unmerged branches get a bundle", tc.code, e.Archive)
				}
				if e.Archive.BundlePath != "" && !strings.Contains(gitRun(t, repoRoot, "bundle", "list-heads", e.Archive.BundlePath), tip) {
					t.Fatalf("removed entry has no bundle holding %s: %+v", tip, e.Archive)
				}
				if e.Archive.BundlePath == "" && e.Archive.ContainedIn == "" {
					t.Fatalf("merged entry archive names no containing branch: %+v", e.Archive)
				}
			} else if statErr != nil || branchLeft == "" || result.ReclaimedBytes != 0 {
				t.Fatalf("kept entry was changed: stat=%v branch=%q", statErr, branchLeft)
			}
		})
	}
}

func pruneSnapshot(t *testing.T, repoRoot, registryRoot, path string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString(gitRun(t, repoRoot, "for-each-ref", "--format=%(refname) %(objectname)"))
	b.WriteString(gitRun(t, repoRoot, "worktree", "list", "--porcelain"))
	_ = filepath.Walk(path, func(p string, info os.FileInfo, err error) error {
		if err == nil {
			b.WriteString(p + " " + info.Mode().String() + " " + info.ModTime().String() + "\n")
			if info.Mode().IsRegular() {
				data, _ := os.ReadFile(p)
				b.Write(data)
			}
		}
		return nil
	})
	entries, _ := os.ReadDir(registryRoot)
	for _, e := range entries {
		data, _ := os.ReadFile(filepath.Join(registryRoot, e.Name()))
		b.WriteString(e.Name())
		b.Write(data)
	}
	return b.String()
}

func TestReapPruneDryRunChangesNothingAndASecondRunIsANoOp(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	pruneCommit(t, path, "work.txt")
	gitRun(t, repoRoot, "branch", "integration", branch)
	before := pruneSnapshot(t, repoRoot, registryRoot, path)
	dry := pruneReap(t, repoRoot, worktreeRoot, registryRoot, true, true)
	if e := dry.Entries[0]; e.Outcome != reaper.WorktreeReapWouldRemove || e.Archive != nil || dry.ReclaimableBytes != e.SizeBytes || dry.ReclaimableBytes <= 0 || dry.ReclaimedBytes != 0 {
		t.Fatalf("dry run = %+v", dry)
	}
	if after := pruneSnapshot(t, repoRoot, registryRoot, path); after != before {
		t.Fatal("dry run changed refs, worktrees or registry rows")
	}
	if real := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, false); real.Removed != 1 || real.ReclaimedBytes != dry.ReclaimableBytes {
		t.Fatalf("reap = %+v", real)
	}
	refs := gitRun(t, repoRoot, "for-each-ref")
	again, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repoRoot, WorktreeRoot: worktreeRoot, RegistryRoot: registryRoot})
	if err != nil || len(again.Entries) != 0 || again.ReclaimedBytes != 0 || gitRun(t, repoRoot, "for-each-ref") != refs {
		t.Fatalf("second reap was not a no-op: %+v %v", again, err)
	}
}

func TestReapPruneResolvesHEADInTheRepoRootWorktree(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	pruneCommit(t, path, "work.txt")
	side := filepath.Join(t.TempDir(), "side")
	gitRun(t, repoRoot, "branch", "side", branch)
	gitRun(t, repoRoot, "worktree", "add", "-q", side, "side")
	result := pruneReap(t, side, worktreeRoot, registryRoot, false, false)
	if e := result.Entries[0]; e.Outcome != reaper.WorktreeReapRemoved || e.Code != "no_commits" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestReapPruneNamesTheNearestBranchAndProvesContentAgainstIt(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, _ := reapTestFixture(t, registry.StateIdle, "bounded")
	gitRun(t, repoRoot, "branch", "integration")
	integration := filepath.Join(t.TempDir(), "integration")
	gitRun(t, repoRoot, "worktree", "add", "-q", integration, "integration")
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		pruneCommit(t, integration, name)
	}
	gitRun(t, path, "reset", "-q", "--hard", "integration")
	pruneCommit(t, path, "lane.txt")
	kept := pruneReap(t, repoRoot, worktreeRoot, registryRoot, true, false).Entries[0]
	if kept.Outcome != reaper.WorktreeReapPreserved || !strings.Contains(kept.Reason, "1 commit(s) beyond refs/heads/integration") {
		t.Fatalf("unmerged reason = %+v", kept)
	}
	gitRun(t, integration, "cherry-pick", "-x", strings.TrimSpace(gitRun(t, path, "rev-parse", "HEAD")))
	landed := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, false).Entries[0]
	if landed.Outcome != reaper.WorktreeReapRemoved || landed.Code != "landed_content" || !strings.Contains(landed.Reason, "refs/heads/integration") {
		t.Fatalf("patch-landed entry = %+v", landed)
	}
}

func TestReapPruneForceRefusesABranchThatMovedAfterArchiving(t *testing.T) {
	for _, step := range []string{"archived", "removed"} {
		t.Run(step, func(t *testing.T) {
			repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
			pruneCommit(t, path, "work.txt")
			var moved string
			reaper.SetReapForceHook(func(at string) {
				if at != step {
					return
				}
				if at == "archived" {
					pruneCommit(t, path, "late.txt")
					moved = strings.TrimSpace(gitRun(t, path, "rev-parse", "HEAD"))
					return
				}
				old := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", branch))
				moved = strings.TrimSpace(gitRun(t, repoRoot, "commit-tree", old+"^{tree}", "-p", old, "-m", "late"))
				gitRun(t, repoRoot, "update-ref", "refs/heads/"+branch, moved, old)
			})
			t.Cleanup(func() { reaper.SetReapForceHook(nil) })
			result := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, true)
			if e := result.Entries[0]; e.Outcome == reaper.WorktreeReapRemoved {
				t.Fatalf("forced reap removed a branch that moved after archiving: %+v", e)
			}
			if got := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", branch)); got != moved {
				t.Fatalf("branch = %s, want the post-archive commit %s kept", got, moved)
			}
			if _, err := os.Stat(path); step == "archived" && err != nil {
				t.Fatalf("checkout removed although it moved after archiving: %v", err)
			}
		})
	}
}

func TestReapPruneDryRunLeavesTheWorktreeIndexAlone(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	pruneCommit(t, path, "work.txt")
	gitRun(t, repoRoot, "branch", "integration", branch)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(path, "README.md"), later, later); err != nil {
		t.Fatal(err)
	}
	index := strings.TrimSpace(gitRun(t, path, "rev-parse", "--path-format=absolute", "--git-path", "index"))
	read := func() (string, time.Time) {
		data, err := os.ReadFile(index)
		info, serr := os.Stat(index)
		if err != nil || serr != nil {
			t.Fatalf("read index: %v %v", err, serr)
		}
		return string(data), info.ModTime()
	}
	beforeBytes, beforeTime := read()
	if e := pruneReap(t, repoRoot, worktreeRoot, registryRoot, true, false).Entries[0]; e.Outcome != reaper.WorktreeReapWouldRemove {
		t.Fatalf("dry run = %+v", e)
	}
	afterBytes, afterTime := read()
	if afterBytes != beforeBytes || !afterTime.Equal(beforeTime) {
		t.Fatal("dry run rewrote the linked worktree's index")
	}
}

func TestReapPruneForceRefusesTrackedBytesHiddenAfterArchiving(t *testing.T) {
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(flag, func(t *testing.T) {
			repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
			pruneCommit(t, path, "work.txt")
			reaper.SetReapForceHook(func(at string) {
				if at != "archived" {
					return
				}
				gitRun(t, path, "update-index", flag, "work.txt")
				if err := os.WriteFile(filepath.Join(path, "work.txt"), []byte("written after the archive\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			})
			t.Cleanup(func() { reaper.SetReapForceHook(nil) })
			result := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, true)
			if e := result.Entries[0]; e.Outcome == reaper.WorktreeReapRemoved {
				t.Fatalf("forced reap removed hidden tracked bytes: %+v", e)
			}
			if data, err := os.ReadFile(filepath.Join(path, "work.txt")); err != nil || string(data) != "written after the archive\n" {
				t.Fatalf("hidden tracked bytes lost: %q %v", data, err)
			}
			if strings.TrimSpace(gitRun(t, repoRoot, "branch", "--list", branch)) == "" {
				t.Fatal("branch deleted")
			}
		})
	}
}

func TestReapPruneForceRefusesASymbolicLaneRef(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	main := strings.TrimSpace(gitRun(t, repoRoot, "symbolic-ref", "HEAD"))
	mainTip := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", main))
	gitRun(t, repoRoot, "symbolic-ref", "refs/heads/"+branch, main)
	result := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, true)
	if e := result.Entries[0]; e.Outcome == reaper.WorktreeReapRemoved || e.Archive != nil {
		t.Fatalf("forced reap acted on a symbolic lane ref: %+v", e)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", main)); got != mainTip {
		t.Fatalf("%s = %s, want %s", main, got, mainTip)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("worktree removed: %v", err)
	}
}

func TestReapPruneForceRechecksTheLaneRefBeforeDeleting(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	pruneCommit(t, path, "work.txt")
	tip := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", branch))
	reaper.SetReapForceHook(func(at string) {
		if at == "removed" {
			gitRun(t, repoRoot, "branch", "other", tip)
			gitRun(t, repoRoot, "symbolic-ref", "refs/heads/"+branch, "refs/heads/other")
		}
	})
	t.Cleanup(func() { reaper.SetReapForceHook(nil) })
	result := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, true)
	if e := result.Entries[0]; e.Outcome == reaper.WorktreeReapRemoved {
		t.Fatalf("forced reap deleted through a symbolic lane ref: %+v", e)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", "refs/heads/other")); got != tip {
		t.Fatalf("referent other = %s, want %s", got, tip)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "symbolic-ref", "refs/heads/"+branch)); got != "refs/heads/other" {
		t.Fatalf("symbolic lane ref = %q, want it kept", got)
	}
}

func TestReapPruneForceKeepsTheLaneWhenTheBundlePrerequisiteLosesItsBranch(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	main := strings.TrimSpace(gitRun(t, repoRoot, "symbolic-ref", "HEAD"))
	first := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", "HEAD"))
	pruneCommit(t, repoRoot, "base.txt")
	base := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", "HEAD"))
	gitRun(t, path, "reset", "-q", "--hard", base)
	pruneCommit(t, path, "lane.txt")
	tip := strings.TrimSpace(gitRun(t, path, "rev-parse", "HEAD"))
	reaper.SetReapForceHook(func(at string) {
		if at == "pinned" {
			gitRun(t, repoRoot, "update-ref", main, first, base)
		}
	})
	t.Cleanup(func() { reaper.SetReapForceHook(nil) })
	result := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, true)
	if e := result.Entries[0]; e.Outcome == reaper.WorktreeReapRemoved {
		t.Fatalf("forced reap deleted the lane after its bundle's prerequisite lost its branch: %+v", e)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", branch)); got != tip {
		t.Fatalf("lane = %s, want it kept at %s", got, tip)
	}
}

func TestReapPruneASymbolicAliasIsNotCustody(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	pruneCommit(t, path, "lane.txt")
	gitRun(t, repoRoot, "symbolic-ref", "refs/heads/integration", "refs/heads/"+branch)
	e := pruneReap(t, repoRoot, worktreeRoot, registryRoot, true, false).Entries[0]
	if e.Outcome != reaper.WorktreeReapPreserved || e.Code != "unmerged" {
		t.Fatalf("an alias of the lane was taken as custody: %+v", e)
	}
}

func TestReapPruneLandedContentPinsThinBundlePrerequisites(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	first := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", "HEAD"))
	gitRun(t, repoRoot, "branch", "integration")
	integration := filepath.Join(t.TempDir(), "integration")
	gitRun(t, repoRoot, "worktree", "add", "-q", integration, "integration")
	pruneCommit(t, integration, "p.txt")
	p := strings.TrimSpace(gitRun(t, integration, "rev-parse", "HEAD"))
	gitRun(t, repoRoot, "worktree", "remove", integration)
	gitRun(t, path, "reset", "-q", "--hard", p)
	pruneCommit(t, path, "lane.txt")
	tip := strings.TrimSpace(gitRun(t, path, "rev-parse", "HEAD"))
	for _, name := range []string{"p.txt", "lane.txt"} {
		if err := os.WriteFile(filepath.Join(repoRoot, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, repoRoot, "add", "p.txt", "lane.txt")
	gitRun(t, repoRoot, "commit", "-qm", "copy the lane's content onto main")
	reaper.SetReapForceHook(func(at string) {
		if at == "landed_archived" {
			gitRun(t, repoRoot, "update-ref", "refs/heads/integration", first, p)
		}
	})
	t.Cleanup(func() { reaper.SetReapForceHook(nil) })
	result := pruneReap(t, repoRoot, worktreeRoot, registryRoot, false, false)
	if e := result.Entries[0]; e.Outcome == reaper.WorktreeReapRemoved {
		t.Fatalf("landed-content reap deleted the lane after its bundle prerequisite lost its branch: %+v", e)
	}
	if got := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", branch)); got != tip {
		t.Fatalf("lane = %s, want it kept at %s", got, tip)
	}
}

func TestReapPruneRefusesARepositoryWithGrafts(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, _, _ := reapTestFixture(t, registry.StateIdle, "bounded")
	grafts := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", "--path-format=absolute", "--git-path", "info/grafts"))
	if err := os.MkdirAll(filepath.Dir(grafts), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(grafts, []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repoRoot, WorktreeRoot: worktreeRoot, RegistryRoot: registryRoot}); err == nil || !strings.Contains(err.Error(), "info/grafts") {
		t.Fatalf("reap ran in a repository with grafts: %v", err)
	}
}

func TestReapPruneExplainsAShallowClone(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, _, _ := reapTestFixture(t, registry.StateIdle, "bounded")
	head := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", "HEAD"))
	shallow := strings.TrimSpace(gitRun(t, repoRoot, "rev-parse", "--path-format=absolute", "--git-path", "shallow"))
	if err := os.WriteFile(shallow, []byte(head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repoRoot, WorktreeRoot: worktreeRoot, RegistryRoot: registryRoot})
	if err == nil || !strings.Contains(err.Error(), "shallow clone") || !strings.Contains(err.Error(), "git fetch --unshallow") {
		t.Fatalf("reap in a shallow clone: %v", err)
	}
}
