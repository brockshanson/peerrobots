package reaper_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func reapTestFixture(t *testing.T, state registry.State, tenure string) (repoRoot, worktreeRoot, registryRoot, engagementID, path, branch string) {
	t.Helper()
	repoRoot = gitTestRepo(t)
	worktreeRoot = filepath.Join(t.TempDir(), "worktrees")
	registryRoot = t.TempDir()

	engagementID = "eng_reap_test"
	branch = worktree.BranchName("codex", engagementID)
	var err error
	path, err = worktree.Create(context.Background(), repoRoot, worktreeRoot, engagementID, branch, "HEAD")
	if err != nil {
		t.Fatalf("worktree.Create: %v", err)
	}

	pathCopy := path
	row := &registry.Row{
		EngagementID: engagementID,
		Seat:         "codex",
		State:        state,
		Tenure:       tenure,
		Workdir:      &pathCopy,
	}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("registry.Create: %v", err)
	}
	return repoRoot, worktreeRoot, registryRoot, engagementID, path, branch
}

func writeReapTestLease(t *testing.T, registryRoot, engagementID, host string, pid int, expiresAt time.Time) {
	t.Helper()
	lease := map[string]interface{}{
		"lease_schema_version": "1.1.0",
		"engagement_id":        engagementID,
		"pid":                  pid,
		"host":                 host,
		"clock_source":         "test",
		"renewed_at":           time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
		"lease_expires_at":     expiresAt.UTC().Format(time.RFC3339),
		"lease_ttl_seconds":    3600,
		"renewal_count":        40,
	}
	data, err := json.Marshal(lease)
	if err != nil {
		t.Fatalf("marshal lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(registryRoot, engagementID+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write lease: %v", err)
	}
}

func TestReapEngagementWorktrees_ReapsInvokingWithAbandonedLease(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, engagementID, path, branch := reapTestFixture(t, registry.StateInvoking, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	writeReapTestLease(t, registryRoot, engagementID, "test-host", 999999, time.Now().Add(-time.Hour))

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
		Probe:        func(int) bool { return false },
		Host:         "test-host",
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Removed != 1 || result.Preserved != 0 || result.Skipped != 0 {
		t.Fatalf("expected removed=1 preserved=0 skipped=0, got %+v", result)
	}
	entry := result.Entries[0]
	if entry.Outcome != reaper.WorktreeReapRemoved {
		t.Fatalf("expected outcome removed, got %s (%s)", entry.Outcome, entry.Reason)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir %s to be removed, stat err=%v", path, err)
	}
	if got := gitRun(t, repoRoot, "branch", "--list", branch); got != "" {
		t.Fatalf("expected branch %s to be deleted, got %q", branch, got)
	}
}

func TestReapEngagementWorktrees_ReapsMintingWithAbandonedLease(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, engagementID, path, branch := reapTestFixture(t, registry.StateMinting, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	now := time.Now().UTC()
	writeReapTestLease(t, registryRoot, engagementID, "test-host", 999999, now.Add(-time.Hour))

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
		Now:          func() time.Time { return now },
		Probe:        func(int) bool { return false },
		Host:         "test-host",
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Removed != 1 || result.Preserved != 0 || result.Skipped != 0 {
		t.Fatalf("abandoned minting row must be reaped: expected removed=1 preserved=0 skipped=0, got %+v", result)
	}
	entry := result.Entries[0]
	if entry.Outcome != reaper.WorktreeReapRemoved {
		t.Fatalf("abandoned minting row outcome = %s (%s), want removed", entry.Outcome, entry.Reason)
	}
	if !strings.Contains(entry.Reason, "state=minting, lease_state=abandoned") {
		t.Fatalf("removed minting row must surface its abandoned-lease reason, got %q", entry.Reason)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected abandoned minting worktree dir %s to be removed, stat err=%v", path, err)
	}
	if got := gitRun(t, repoRoot, "branch", "--list", branch); got != "" {
		t.Fatalf("expected branch %s to be deleted, got %q", branch, got)
	}
}

func TestReapEngagementWorktrees_MintingLeaseEvidenceMustNotAuthorizeWithoutAbandonment(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name       string
		writeLease bool
		host       string
		expiresAt  time.Time
		probe      func(int) bool
		wantState  string
	}{
		{
			name:      "no lease",
			wantState: "minting",
		},
		{
			name:       "live local lease",
			writeLease: true,
			host:       "test-host",
			expiresAt:  now.Add(time.Hour),
			probe:      func(int) bool { return true },
			wantState:  "invoking",
		},
		{
			name:       "expired foreign-host lease",
			writeLease: true,
			host:       "other-host",
			expiresAt:  now.Add(-time.Hour),
			probe:      func(int) bool { return false },
			wantState:  "unknown-liveness",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot, worktreeRoot, registryRoot, engagementID, path, _ := reapTestFixture(t, registry.StateMinting, "bounded")
			archiveRoot := filepath.Join(t.TempDir(), "archive")
			if tc.writeLease {
				writeReapTestLease(t, registryRoot, engagementID, tc.host, 999999, tc.expiresAt)
			}

			result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
				RepoRoot:     repoRoot,
				WorktreeRoot: worktreeRoot,
				RegistryRoot: registryRoot,
				ArchiveRoot:  archiveRoot,
				Now:          func() time.Time { return now },
				Probe:        tc.probe,
				Host:         "test-host",
			})
			if err != nil {
				t.Fatalf("ReapEngagementWorktrees: %v", err)
			}
			if result.Skipped != 1 || result.Removed != 0 || result.Preserved != 0 {
				t.Fatalf("non-abandoned minting row must be skipped, got %+v", result)
			}
			entry := result.Entries[0]
			if entry.Outcome != reaper.WorktreeReapSkipped {
				t.Fatalf("outcome = %s (%s), want skipped", entry.Outcome, entry.Reason)
			}
			if !strings.Contains(entry.Reason, "state=minting, lease_state="+tc.wantState) {
				t.Fatalf("skip reason must surface minting lease state %q, got %q", tc.wantState, entry.Reason)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("non-abandoned minting worktree must survive: %v", err)
			}
		})
	}
}

func TestReapEngagementWorktrees_LeaseLessMintingNeedsOldDeadLocalOrigin(t *testing.T) {
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	const host = "test-host"
	const pid = 424242
	old := now.Add(-3 * time.Hour)
	atBound := now.Add(-2 * time.Hour)
	young := now.Add(-time.Hour)

	for _, tc := range []struct {
		name     string
		created  time.Time
		mintHost string
		mintPID  *int
		pidAlive bool
		dirty    bool
		outcome  reaper.WorktreeReapOutcome
		probe    bool
		reason   string
	}{
		{"old dead local is removed", old, host, intPtr(pid), false, false, reaper.WorktreeReapRemoved, true, "abandoned before it started"},
		{"old dead local dirty worktree is preserved", old, host, intPtr(pid), false, true, reaper.WorktreeReapPreserved, true, "has local changes"},
		{"old alive local is skipped", old, host, intPtr(pid), true, false, reaper.WorktreeReapSkipped, true, "mint_pid is alive"},
		{"old foreign host is skipped", old, "other-host", intPtr(pid), false, false, reaper.WorktreeReapSkipped, false, "mint_host differs from this host"},
		{"mint exactly at bound is skipped", atBound, host, intPtr(pid), false, false, reaper.WorktreeReapSkipped, false, "mint age is below"},
		{"young dead local is skipped", young, host, intPtr(pid), false, false, reaper.WorktreeReapSkipped, false, "mint age is below"},
		{"legacy row without mint pid is skipped", old, host, nil, false, false, reaper.WorktreeReapSkipped, false, "legacy row has no mint_pid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot, worktreeRoot, registryRoot, engagementID, path, _ := reapTestFixture(t, registry.StateMinting, "bounded")
			archiveRoot := filepath.Join(t.TempDir(), "archive")
			if _, err := registry.Update(registryRoot, engagementID, func(row *registry.Row) error {
				row.CreatedAt = tc.created.Format(time.RFC3339)
				row.MintHost = tc.mintHost
				row.MintPID = tc.mintPID
				return nil
			}); err != nil {
				t.Fatalf("seed mint origin: %v", err)
			}
			if tc.dirty {
				if err := os.WriteFile(filepath.Join(path, "untracked-proof.txt"), []byte("do not discard\n"), 0o644); err != nil {
					t.Fatalf("write untracked evidence: %v", err)
				}
			}

			probed := false
			result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
				RepoRoot:     repoRoot,
				WorktreeRoot: worktreeRoot,
				RegistryRoot: registryRoot,
				ArchiveRoot:  archiveRoot,
				Now:          func() time.Time { return now },
				Probe: func(int) bool {
					probed = true
					return tc.pidAlive
				},
				Host: host,
			})
			if err != nil {
				t.Fatalf("ReapEngagementWorktrees: %v", err)
			}
			if len(result.Entries) != 1 {
				t.Fatalf("entries = %d, want 1: %+v", len(result.Entries), result)
			}
			entry := result.Entries[0]
			if entry.Outcome != tc.outcome {
				t.Fatalf("outcome = %s (%s), want %s", entry.Outcome, entry.Reason, tc.outcome)
			}
			if !strings.Contains(entry.Reason, tc.reason) {
				t.Fatalf("reason = %q, want evidence %q", entry.Reason, tc.reason)
			}
			if probed != tc.probe {
				t.Fatalf("pid probe called = %v, want %v", probed, tc.probe)
			}
			if tc.outcome == reaper.WorktreeReapRemoved {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("removed worktree survives: %v", err)
				}
			} else if _, err := os.Stat(path); err != nil {
				t.Fatalf("non-removed worktree must survive: %v", err)
			}
		})
	}
}

func intPtr(v int) *int { return &v }

func TestReapEngagementWorktrees_AbandonedMintingLeaseStillPreservesDirtyWorktree(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, engagementID, path, branch := reapTestFixture(t, registry.StateMinting, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	now := time.Now().UTC()
	writeReapTestLease(t, registryRoot, engagementID, "test-host", 999999, now.Add(-time.Hour))
	if err := os.WriteFile(filepath.Join(path, "dirty.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatalf("write dirty file: %v", err)
	}

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
		Now:          func() time.Time { return now },
		Probe:        func(int) bool { return false },
		Host:         "test-host",
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Removed != 0 || result.Preserved != 1 || result.Skipped != 0 {
		t.Fatalf("dirty abandoned minting row must be preserved, got %+v", result)
	}
	entry := result.Entries[0]
	if entry.Outcome != reaper.WorktreeReapPreserved {
		t.Fatalf("dirty abandoned minting outcome = %s (%s), want preserved", entry.Outcome, entry.Reason)
	}
	if !strings.Contains(entry.Reason, "has local changes") {
		t.Fatalf("preservation reason must remain the dirty-worktree gate, got %q", entry.Reason)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("dirty abandoned minting worktree must survive: %v", err)
	}
	if got := gitRun(t, repoRoot, "branch", "--list", branch); got == "" {
		t.Fatalf("dirty abandoned minting branch %s must survive", branch)
	}
}

func TestReapEngagementWorktrees_AbandonedLeaseStillPreservesDirtyWorktree(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, engagementID, path, branch := reapTestFixture(t, registry.StateInvoking, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	writeReapTestLease(t, registryRoot, engagementID, "test-host", 999999, time.Now().Add(-time.Hour))
	if err := os.WriteFile(filepath.Join(path, "dirty.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatalf("write dirty file: %v", err)
	}

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
		Probe:        func(int) bool { return false },
		Host:         "test-host",
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Removed != 0 || result.Preserved != 1 || result.Skipped != 0 {
		t.Fatalf("expected removed=0 preserved=1 skipped=0, got %+v", result)
	}
	entry := result.Entries[0]
	if entry.Outcome != reaper.WorktreeReapPreserved {
		t.Fatalf("expected outcome preserved, got %s (%s)", entry.Outcome, entry.Reason)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected worktree dir %s to survive, got %v", path, err)
	}
	if got := gitRun(t, repoRoot, "branch", "--list", branch); got == "" {
		t.Fatalf("expected branch %s to survive", branch)
	}
}

func TestReapEngagementWorktrees_SkipsInvokingWithLiveLease(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, _ := reapTestFixture(t, registry.StateInvoking, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	writeReapTestLease(t, registryRoot, "eng_reap_test", "test-host", os.Getpid(), time.Now().Add(time.Hour))

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
		Probe:        func(int) bool { return true },
		Host:         "test-host",
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Skipped != 1 || result.Removed != 0 || result.Preserved != 0 {
		t.Fatalf("expected skipped=1, got %+v", result)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("live in-flight worktree must survive: %v", err)
	}
}

func TestReapEngagementWorktrees_SkipsInvokingWithCrossHostLease(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, _ := reapTestFixture(t, registry.StateInvoking, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	writeReapTestLease(t, registryRoot, "eng_reap_test", "other-host", 999999, time.Now().Add(-time.Hour))

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
		Probe:        func(int) bool { return false },
		Host:         "test-host",
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Skipped != 1 || result.Removed != 0 || result.Preserved != 0 {
		t.Fatalf("expected skipped=1, got %+v", result)
	}
	if result.Entries[0].Reason == "" {
		t.Fatal("skip reason must name why (lease_state=unknown-liveness)")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cross-host-leased worktree must survive: %v", err)
	}
}

func TestReapEngagementWorktrees_RemovesCleanMergedWorktree(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, engagementID, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Removed != 1 || result.Preserved != 0 || result.Skipped != 0 {
		t.Fatalf("expected removed=1 preserved=0 skipped=0, got %+v", result)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(result.Entries))
	}
	entry := result.Entries[0]
	if entry.Outcome != reaper.WorktreeReapRemoved {
		t.Fatalf("expected outcome removed, got %s (%s)", entry.Outcome, entry.Reason)
	}
	if entry.Archive == nil {
		t.Fatal("removed entry must record its archive")
	}
	if entry.Archive.BundlePath != "" || entry.Archive.ContainedIn == "" {
		t.Fatalf("a merged worktree archives no bundle and names its containing branch: %+v", entry.Archive)
	}
	for _, artifact := range []string{entry.Archive.TarPath, entry.Archive.ManifestPath} {
		if _, err := os.Stat(artifact); err != nil {
			t.Fatalf("archive artifact %s: %v", artifact, err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir %s to be removed, stat err=%v", path, err)
	}
	if got := gitRun(t, repoRoot, "branch", "--list", branch); got != "" {
		t.Fatalf("expected branch %s to be deleted, got %q", branch, got)
	}
	reloaded, err := registry.Load(registryRoot, engagementID)
	if err != nil {
		t.Fatalf("registry.Load after reap: %v", err)
	}
	if reloaded.Workdir != nil {
		t.Fatalf("expected registry row's workdir cleared after removal, got %v", *reloaded.Workdir)
	}
}

func TestReapEngagementWorktrees_PreservesUntrackedEvidence(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, engagementID, path, branch := reapTestFixture(t, registry.StateIdle, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")

	const evidenceFile = "raw-agent-evidence.md"
	if err := os.WriteFile(filepath.Join(path, evidenceFile), []byte("untracked evidence\n"), 0o644); err != nil {
		t.Fatalf("write untracked evidence: %v", err)
	}
	if got := gitRun(t, path, "status", "--porcelain"); got != "?? "+evidenceFile+"\n" {
		t.Fatalf("positive control: expected git status --porcelain to report the untracked evidence, got %q", got)
	}

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Removed != 0 || result.Preserved != 1 || result.Skipped != 0 {
		t.Fatalf("expected removed=0 preserved=1 skipped=0, got %+v", result)
	}
	entry := result.Entries[0]
	if entry.Outcome != reaper.WorktreeReapPreserved {
		t.Fatalf("expected outcome preserved, got %s", entry.Outcome)
	}
	if !strings.Contains(entry.Reason, "has local changes") || !strings.Contains(entry.Reason, "?? "+evidenceFile) {
		t.Fatalf("expected preservation reason to name the porcelain guard and untracked evidence, got %q", entry.Reason)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected worktree dir %s to survive, got %v", path, err)
	}
	if _, err := os.Stat(filepath.Join(path, evidenceFile)); err != nil {
		t.Fatalf("expected untracked evidence to survive untouched: %v", err)
	}
	if got := gitRun(t, repoRoot, "branch", "--list", branch); got == "" {
		t.Fatalf("expected branch %s to survive", branch)
	}
	reloaded, err := registry.Load(registryRoot, engagementID)
	if err != nil {
		t.Fatalf("registry.Load after reap: %v", err)
	}
	if reloaded.Workdir == nil || *reloaded.Workdir != path {
		t.Fatalf("expected registry row's workdir untouched, got %v", reloaded.Workdir)
	}
}

func TestReapEngagementWorktrees_SkipsResumableTenure(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, _ := reapTestFixture(t, registry.StateIdle, "resumable")
	archiveRoot := filepath.Join(t.TempDir(), "archive")

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Skipped != 1 || result.Removed != 0 || result.Preserved != 0 {
		t.Fatalf("expected skipped=1, got %+v", result)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("resumable worktree must survive: %v", err)
	}
}

func TestReapEngagementWorktrees_SkipsInFlightEngagement(t *testing.T) {
	repoRoot, worktreeRoot, registryRoot, _, path, _ := reapTestFixture(t, registry.StateInvoking, "bounded")
	archiveRoot := filepath.Join(t.TempDir(), "archive")

	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: worktreeRoot,
		RegistryRoot: registryRoot,
		ArchiveRoot:  archiveRoot,
	})
	if err != nil {
		t.Fatalf("ReapEngagementWorktrees: %v", err)
	}
	if result.Skipped != 1 || result.Removed != 0 || result.Preserved != 0 {
		t.Fatalf("expected skipped=1, got %+v", result)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("in-flight worktree must survive: %v", err)
	}
}

func TestReapEngagementWorktrees_EmptyRootIsNotAnError(t *testing.T) {
	repoRoot := gitTestRepo(t)
	result, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{
		RepoRoot:     repoRoot,
		WorktreeRoot: filepath.Join(t.TempDir(), "never-created"),
		RegistryRoot: t.TempDir(),
		ArchiveRoot:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("expected a missing worktree root to be a no-op, got %v", err)
	}
	if result.Removed != 0 || result.Preserved != 0 || result.Skipped != 0 {
		t.Fatalf("expected an empty result, got %+v", result)
	}
}

func TestTwoSweepsAddUp(t *testing.T) {
	got := reaper.WorktreeReapResult{Entries: []reaper.WorktreeReapEntry{{EngagementID: "a"}}, Removed: 1, Preserved: 2, Skipped: 3, WouldRemove: 4, ReclaimedBytes: 5, ReclaimableBytes: 6}
	got.Add(&reaper.WorktreeReapResult{Entries: []reaper.WorktreeReapEntry{{EngagementID: "b"}}, Removed: 10, Preserved: 20, Skipped: 30, WouldRemove: 40, ReclaimedBytes: 50, ReclaimableBytes: 60})
	want := reaper.WorktreeReapResult{Entries: []reaper.WorktreeReapEntry{{EngagementID: "a"}, {EngagementID: "b"}}, Removed: 11, Preserved: 22, Skipped: 33, WouldRemove: 44, ReclaimedBytes: 55, ReclaimableBytes: 66}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
