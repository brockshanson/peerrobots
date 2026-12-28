//go:build unix

package reaper_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestWorktreeReap_NudgeAdmittedMidInspectKeepsTheWorktree(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, id, path, _ := reapTestFixture(t, registry.StateIdle, "bounded")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "admit")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nfor a in \"$@\"; do if [ \"$a\" = status ] && [ -f " + marker + " ]; then touch " + marker + ".hit; fi; done\nexec " + realGit + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Admit the nudge (the real CAS: idle -> invoking under the row lock)
	// the first time the reap shells out to `git status`.
	reaper.SetReapInspectHook(func() {
		if _, err := os.Stat(marker + ".hit"); err != nil {
			return
		}
		_ = os.Remove(marker)
		_ = os.Remove(marker + ".hit")
		if _, err := registry.Update(registryRoot, id, func(r *registry.Row) error {
			r.State = registry.StateInvoking
			return nil
		}); err != nil {
			t.Errorf("admit nudge: %v", err)
		}
	})
	defer reaper.SetReapInspectHook(nil)

	res, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot: repoRoot, WorktreeRoot: worktreeRoot, RegistryRoot: registryRoot,
		ArchiveRoot: filepath.Join(t.TempDir(), "archive"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Outcome == reaper.WorktreeReapRemoved {
		t.Fatalf("reap entries = %+v; a worktree under an admitted nudge must not be removed", res.Entries)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("worktree gone after a raced reap: %v", err)
	}
	row, err := registry.Load(registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateInvoking || row.Workdir == nil || *row.Workdir != path {
		t.Fatalf("row = state %s workdir %v; want the nudged row untouched", row.State, row.Workdir)
	}
}
