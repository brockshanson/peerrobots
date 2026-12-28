//go:build !windows

package status_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/hostilerepo"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

func TestHostileRepositoryNeverRunsInStatus(t *testing.T) {
	for _, kind := range hostilerepo.Kinds {
		t.Run(kind, func(t *testing.T) {
			repo := elj0GitRepo(t)
			tr := hostilerepo.New(t)
			tr.Base(repo, kind)
			base := strings.TrimSpace(elj0Git(t, repo, "rev-parse", "HEAD"))
			lane := filepath.Join(repo, ".peerrobots", "worktrees", "eng_hostile")
			elj0Git(t, repo, "worktree", "add", "-q", "-b", "hostile", lane, base)
			tr.Plant(lane, kind)
			tr.Live(lane, kind)
			root := t.TempDir()
			row := &registry.Row{EngagementSchemaVersion: "3.0.0", EngagementID: "eng_hostile", Name: "hire-x", Verb: "hire", Seat: "codex", DriverTier: "cli",
				Tenure: "bounded", Integration: "none", State: registry.StateInvoking, Workdir: &lane, BaseCommit: base, CreatedAt: "2026-12-12T10:00:00Z"}
			if err := registry.Create(root, row); err != nil {
				t.Fatal(err)
			}
			report, err := status.Query(status.Options{RegistryRoot: root, LogDir: filepath.Join(root, "none"), IncludeTerminal: true})
			if err != nil {
				t.Fatal(err)
			}
			tr.Quiet("status")
			if len(report.Snapshots) != 1 || len(report.Snapshots[0].ChangedPaths) == 0 && kind != "gitlink" && kind != "submodule" {
				t.Fatalf("no changed paths: %+v", report.Snapshots)
			}
		})
	}
}
