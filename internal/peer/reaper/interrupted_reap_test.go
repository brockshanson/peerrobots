package reaper_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestAReapGoesOnAfterOneThatWasKilled(t *testing.T) {
	for _, running := range []bool{true, false} {
		repo, worktrees, rows, id, path, _ := reapTestFixture(t, registry.StateIdle, "bounded")
		if _, err := registry.Update(rows, id, func(r *registry.Row) error { r.Workdir = nil; return nil }); err != nil {
			t.Fatal(err)
		}
		if running {
			unlock, err := lockfile.Acquire(filepath.Join(rows, id+".reap.lock"), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
		}
		result, err := reaper.ReapEngagementWorktrees(t.Context(), reaper.WorktreeReapOptions{RepoRoot: repo, WorktreeRoot: worktrees, RegistryRoot: rows, ArchiveRoot: filepath.Join(t.TempDir(), "archive")})
		if err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Stat(path)
		if kept := statErr == nil; kept != running {
			t.Errorf("another reap is running %t: folder kept %t, %+v", running, kept, result.Entries)
		}
		if running && !strings.Contains(result.Entries[0].Reason, "worktree kept") {
			t.Errorf("%+v", result.Entries)
		}
	}
}
