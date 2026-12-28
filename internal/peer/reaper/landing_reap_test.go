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
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func TestReapLandedContentAndConservativePreservation(t *testing.T) {
	for _, mode := range []string{"merged", "cherry-picked", "copied-coalesced", "actual-target", "base-object", "base-expression", "wrong-target", "superset-conflict", "unlanded", "replacement-tree", "replacement-history", "different-mode", "different-bytes", "untracked", "tracked", "missing-base", "dirty-missing-base", "hidden-untracked", "assume-unchanged", "skip-worktree", "live-lease", "unknown-lease"} {
		t.Run(mode, func(t *testing.T) {
			repo, wtRoot, regRoot, id, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
			fork := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
			put := func(dir, name, body string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
			}
			put(path, "landed.txt", "lane result\n")
			gitRun(t, path, "add", "landed.txt")
			gitRun(t, path, "commit", "-qm", "lane change")
			lane := strings.TrimSpace(gitRun(t, path, "rev-parse", "HEAD"))
			baseRef := "HEAD"
			switch mode {
			case "merged", "untracked", "tracked", "hidden-untracked", "assume-unchanged", "skip-worktree", "live-lease", "unknown-lease":
				gitRun(t, repo, "merge", "--ff-only", branch)
			case "cherry-picked":
				put(repo, "README.md", "unrelated base advance\n")
				gitRun(t, repo, "commit", "-qam", "advance base")
				gitRun(t, repo, "cherry-pick", "-x", lane)
			case "copied-coalesced", "actual-target", "base-object", "base-expression", "wrong-target":
				put(repo, "landed.txt", "lane result\n")
				put(repo, "extra.txt", "orchestrator addendum\n")
				gitRun(t, repo, "add", "landed.txt", "extra.txt")
				gitRun(t, repo, "commit", "-qm", "coalesced copy")
			case "superset-conflict":
				put(repo, "landed.txt", "lane result\norchestrator addendum\n")
				gitRun(t, repo, "add", "landed.txt")
				gitRun(t, repo, "commit", "-qm", "superset copy")
			case "replacement-tree", "replacement-history":
				put(repo, "landed.txt", "real different base bytes\n")
				gitRun(t, repo, "add", "landed.txt")
				gitRun(t, repo, "commit", "-qm", "real base")
				target := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
				tree := strings.TrimSpace(gitRun(t, repo, "rev-parse", branch+"^{tree}"))
				parent := fork
				if mode == "replacement-history" {
					parent = lane
				}
				replacement := strings.TrimSpace(gitRun(t, repo, "commit-tree", tree, "-p", parent, "-m", "spoof target"))
				gitRun(t, repo, "replace", target, replacement)
				if got, want := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD^{tree}")), strings.TrimSpace(gitRun(t, repo, "rev-parse", branch+"^{tree}")); got != want {
					t.Fatalf("replacement control failed %s != %s", got, want)
				}
				if mode == "replacement-history" && strings.TrimSpace(gitRun(t, repo, "rev-list", "--count", "HEAD.."+branch)) != "0" {
					t.Fatal("replacement did not hide ahead commits")
				}
			case "different-mode":
				put(repo, "landed.txt", "lane result\n")
				gitRun(t, repo, "add", "landed.txt")
				gitRun(t, repo, "update-index", "--chmod=+x", "landed.txt")
				gitRun(t, repo, "commit", "-qm", "different executable mode")
			case "different-bytes":
				put(repo, "landed.txt", "lane  result\n")
				gitRun(t, repo, "add", "landed.txt")
				gitRun(t, repo, "commit", "-qm", "different whitespace bytes")
			case "missing-base", "dirty-missing-base":
				baseRef = "refs/heads/absent-target"
			}
			if mode == "cherry-picked" {
				if head := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD")); head == lane {
					t.Fatal("fixture did not change commit identity")
				}
				if cherry := strings.TrimSpace(gitRun(t, repo, "cherry", "HEAD", branch)); !strings.HasPrefix(cherry, "- ") {
					t.Fatalf("cherry fixture=%s", cherry)
				}
			}
			if mode == "copied-coalesced" || mode == "actual-target" {
				if cherry := strings.TrimSpace(gitRun(t, repo, "cherry", "HEAD", branch)); !strings.HasPrefix(cherry, "+ ") {
					t.Fatalf("coalesced fixture accidentally patch-id equivalent: %s", cherry)
				}
			}
			if mode == "actual-target" {
				gitRun(t, repo, "branch", "harvest-target", "HEAD")
				gitRun(t, repo, "checkout", "-qb", "other-primary", fork)
				baseRef = "refs/heads/harvest-target"
			}
			if mode == "wrong-target" {
				gitRun(t, repo, "branch", "harvest-target", fork)
				baseRef = "refs/heads/harvest-target"
			}
			if mode == "different-bytes" {
				if cherry := strings.TrimSpace(gitRun(t, repo, "cherry", "HEAD", branch)); !strings.HasPrefix(cherry, "- ") {
					t.Fatalf("whitespace fixture did not expose patch-id equivalence: %s", cherry)
				}
			}
			if mode == "base-object" {
				baseRef = strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
			}
			if mode == "base-expression" {
				baseRef = "HEAD~0"
			}
			if mode == "untracked" || mode == "dirty-missing-base" {
				put(path, "untracked.txt", "keep untracked work\n")
			}
			if mode == "hidden-untracked" {
				gitRun(t, repo, "config", "status.showUntrackedFiles", "no")
				put(path, "hidden.txt", "keep hidden untracked bytes\n")
				if out := gitRun(t, path, "status", "--porcelain"); out != "" {
					t.Fatalf("control did not hide untracked: %q", out)
				}
			}
			if mode == "assume-unchanged" || mode == "skip-worktree" {
				gitRun(t, path, "update-index", "--"+mode, "landed.txt")
				put(path, "landed.txt", "hidden tracked bytes\n")
				if out := gitRun(t, path, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none"); out != "" {
					t.Fatalf("control did not hide index dirt: %q", out)
				}
			}
			if mode == "tracked" {
				put(path, "landed.txt", "keep tracked work\n")
			}
			if mode == "live-lease" || mode == "unknown-lease" {
				if _, err := registry.Update(regRoot, id, func(r *registry.Row) error { r.State = registry.StateInvoking; return nil }); err != nil {
					t.Fatal(err)
				}
				host := "test-host"
				expiry := time.Now().Add(time.Hour)
				if mode == "unknown-lease" {
					host = "different-host"
					expiry = time.Now().Add(-time.Hour)
				}
				writeReapTestLease(t, regRoot, id, host, os.Getpid(), expiry)
			}
			archiveRoot := filepath.Join(t.TempDir(), "archive")
			result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repo, WorktreeRoot: wtRoot, RegistryRoot: regRoot, ArchiveRoot: archiveRoot, BaseRef: baseRef, Host: "test-host", Probe: func(int) bool { return true }})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Entries) != 1 {
				t.Fatalf("result=%+v", result)
			}
			entry := result.Entries[0]
			remove := mode == "merged" || mode == "cherry-picked" || mode == "copied-coalesced" || mode == "actual-target" || mode == "base-object"
			if remove {
				if result.Removed != 1 || entry.Outcome != reaper.WorktreeReapRemoved || entry.Archive == nil {
					t.Fatalf("landed result=%+v", result)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("worktree remains: %v", err)
				}
				if refs := strings.TrimSpace(gitRun(t, repo, "branch", "--list", branch)); refs != "" {
					t.Fatalf("branch remains: %s", refs)
				}
				if entry.Archive.BundlePath == "" && entry.Archive.ContainedIn == "" {
					t.Fatalf("archive holds neither a bundle nor a containing branch: %+v", entry.Archive)
				}
				for _, artifact := range []string{entry.Archive.TarPath, entry.Archive.ManifestPath} {
					if info, err := os.Stat(artifact); err != nil || info.Size() == 0 {
						t.Fatalf("missing archive %s: %v", artifact, err)
					}
				}
				if entry.Archive.BundlePath == "" {
					if strings.TrimSpace(gitRun(t, repo, "merge-base", "--is-ancestor", lane, entry.Archive.ContainedIn)) != "" {
						t.Fatal("unexpected merge-base output")
					}
				} else if heads := gitRun(t, repo, "bundle", "list-heads", entry.Archive.BundlePath); !strings.Contains(heads, lane+" refs/heads/"+branch) {
					t.Fatalf("archive lost exact lane tip: %s", heads)
				}
				row, err := registry.Load(regRoot, id)
				if err != nil || row.Workdir != nil {
					t.Fatalf("registry not cleared: %+v err=%v", row, err)
				}
			} else {
				if result.Removed != 0 || entry.Archive != nil {
					t.Fatalf("unsafe archive/removal: %+v", result)
				}
				if mode == "live-lease" || mode == "unknown-lease" || mode == "missing-base" || mode == "assume-unchanged" || mode == "skip-worktree" {
					if entry.Outcome != reaper.WorktreeReapSkipped {
						t.Fatalf("uncertain eligibility=%+v", entry)
					}
				} else if entry.Outcome != reaper.WorktreeReapPreserved {
					t.Fatalf("unproved content=%+v", entry)
				}
				if mode == "replacement-history" && !strings.Contains(entry.Reason, "1 commit(s) beyond") {
					t.Fatalf("replacement history hid the physical commit count: %+v", entry)
				}
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("preserved worktree missing: %v", err)
				}
				if refs := strings.TrimSpace(gitRun(t, repo, "branch", "--list", branch)); refs == "" {
					t.Fatal("preserved branch missing")
				}
				row, err := registry.Load(regRoot, id)
				if err != nil || row.Workdir == nil || *row.Workdir != path {
					t.Fatalf("preserved row=%+v err=%v", row, err)
				}
				if files, err := os.ReadDir(archiveRoot); err == nil && len(files) > 0 {
					t.Fatalf("uncertain cleanup wrote archive %v", files)
				}
			}
		})
	}
}

func TestReapCustomMergeDriverCannotCertifyUnlandedBytes(t *testing.T) {
	repo, wtRoot, regRoot, id, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	put := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put(repo, "conflict.txt", "fork\n")
	put(repo, ".gitattributes", "conflict.txt merge=keepbase\n")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "shared merge attribute")
	gitRun(t, path, "merge", "--ff-only", strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD")))
	fork := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
	put(path, "conflict.txt", "unlanded lane bytes\n")
	gitRun(t, path, "commit", "-qam", "lane conflict")
	put(repo, "conflict.txt", "different base bytes\n")
	gitRun(t, repo, "commit", "-qam", "base conflict")
	gitRun(t, repo, "config", "merge.keepbase.driver", "true")
	// No --merge-base: that flag needs git 2.40, and a host in this fleet
	// still runs 2.39.5. fork is already HEAD and branch's merge base, so
	// git computes the same one.
	if mb := strings.TrimSpace(gitRun(t, repo, "merge-base", "HEAD", branch)); mb != fork {
		t.Fatalf("fixture assumption: merge base %s, want fork %s", mb, fork)
	}
	merged := strings.TrimSpace(gitRun(t, repo, "merge-tree", "--write-tree", "HEAD", branch))
	baseTree := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD^{tree}"))
	if merged != baseTree {
		t.Fatalf("driver control tree=%q base=%q", merged, baseTree)
	}
	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repo, WorktreeRoot: wtRoot, RegistryRoot: regRoot, ArchiveRoot: filepath.Join(t.TempDir(), "archive"), BaseRef: "HEAD"})
	if err != nil || result.Removed != 0 || len(result.Entries) != 1 || result.Entries[0].Archive != nil {
		t.Fatalf("unlanded custom merge result=%+v error=%v", result, err)
	}
	if got, err := os.ReadFile(filepath.Join(path, "conflict.txt")); err != nil || string(got) != "unlanded lane bytes\n" {
		t.Fatalf("lost lane bytes: %q %v", got, err)
	}
	if row, err := registry.Load(regRoot, id); err != nil || row.Workdir == nil {
		t.Fatalf("lost registry custody: %+v %v", row, err)
	}
	if got := strings.TrimSpace(gitRun(t, repo, "branch", "--list", branch)); got == "" {
		t.Fatal("lost branch")
	}
}

func TestReapGraftsCannotHideUnlandedAncestry(t *testing.T) {
	for _, mode := range []string{"repository", "environment-absolute", "environment-relative"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("GIT_GRAFT_FILE", os.DevNull)
			repo, wtRoot, regRoot, id, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
			gitRun(t, repo, "config", "advice.graftFileDeprecated", "false")
			put := func(dir, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, "grafted.txt"), []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
			}
			put(path, "unlanded lane bytes\n")
			gitRun(t, path, "add", "grafted.txt")
			gitRun(t, path, "commit", "-qm", "lane work")
			put(repo, "different target bytes\n")
			gitRun(t, repo, "add", "grafted.txt")
			gitRun(t, repo, "commit", "-qm", "target work")
			lane := strings.TrimSpace(gitRun(t, repo, "rev-parse", branch))
			target := strings.TrimSpace(gitRun(t, repo, "rev-parse", "HEAD"))
			if count := strings.TrimSpace(gitRun(t, repo, "--no-replace-objects", "rev-list", "--count", "HEAD.."+branch)); count != "1" {
				t.Fatalf("physical ahead control=%q", count)
			}
			graft := []byte(target + " " + lane + "\n")
			write := func(name string) {
				t.Helper()
				if err := os.WriteFile(name, graft, 0644); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "repository":
				if err := os.Unsetenv("GIT_GRAFT_FILE"); err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(repo, ".git", "info", "grafts"))
			case "environment-absolute":
				name := filepath.Join(t.TempDir(), "grafts")
				write(name)
				t.Setenv("GIT_GRAFT_FILE", name)
			case "environment-relative":
				// Git resolves this override relative to each command's cwd.
				t.Setenv("GIT_GRAFT_FILE", "graft-fixture")
				write(filepath.Join(repo, "graft-fixture"))
				write(filepath.Join(path, "graft-fixture"))
				// Exclude only the fixture's configuration, so the positive
				// control tests ancestry without unrelated untracked dirt.
				exclude := filepath.Join(repo, ".git", "info", "exclude")
				old, err := os.ReadFile(exclude)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(exclude, append(old, []byte("\ngraft-fixture\n")...), 0644); err != nil {
					t.Fatal(err)
				}
			}
			resolved := strings.TrimSpace(gitRun(t, repo, "rev-parse", "--git-path", "info/grafts"))
			if count := strings.TrimSpace(gitRun(t, repo, "--no-replace-objects", "rev-list", "--count", "HEAD.."+branch)); count != "0" {
				t.Fatalf("graft did not hide ancestry: %q resolved=%s", count, resolved)
			}
			_, proofErr := worktree.ProveLanded(context.Background(), repo, path, branch, "HEAD")
			result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repo, WorktreeRoot: wtRoot, RegistryRoot: regRoot, ArchiveRoot: filepath.Join(t.TempDir(), "archive"), BaseRef: "HEAD"})
			_, pathErr := os.Stat(path)
			refs := strings.TrimSpace(gitRun(t, repo, "branch", "--list", branch))
			row, rowErr := registry.Load(regRoot, id)
			t.Logf("graft mode=%s resolved=%q result=%+v err=%v pathExists=%t branchExists=%t rowHasWorkdir=%t rowErr=%v proofErr=%v", mode, resolved, result, err, pathErr == nil, refs != "", row != nil && row.Workdir != nil, rowErr, proofErr)
			if proofErr == nil {
				t.Error("direct proof accepted grafted unlanded ancestry")
			}
			if err != nil {
				if !strings.Contains(err.Error(), "grafts") {
					t.Fatalf("reap refused for a reason other than the grafts: %v", err)
				}
			} else if result.Removed != 0 || len(result.Entries) != 1 || result.Entries[0].Archive != nil {
				t.Fatalf("grafted unlanded retirement: %+v %v", result, err)
			}
			if got, err := os.ReadFile(filepath.Join(path, "grafted.txt")); err != nil || string(got) != "unlanded lane bytes\n" {
				t.Fatalf("lost unlanded bytes: %q %v", got, err)
			}
			if row, err := registry.Load(regRoot, id); err != nil || row.Workdir == nil {
				t.Fatalf("lost registry: %+v %v", row, err)
			}
			if refs := strings.TrimSpace(gitRun(t, repo, "branch", "--list", branch)); refs == "" {
				t.Fatal("lost branch")
			}
		})
	}
}
