package reaper_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
)

type artifactReapLauncher struct{}

func (artifactReapLauncher) Seat() driver.SeatID { return "codex" }
func (artifactReapLauncher) Tier() driver.Tier   { return driver.TierProcess }

func (artifactReapLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}

func (artifactReapLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		granted[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Enforced}
	}
	return granted, nil
}

func (artifactReapLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	if e.Workdir == nil {
		return nil, fmt.Errorf("test launcher needs a hire workdir")
	}
	if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte("captured artifact\n"), 0o644); err != nil {
		return nil, err
	}
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(e.Seat),
		DriverTier:      string(driver.TierProcess),
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(e.ModelRequested),
		Usage:           envelope.UnreportedUsage(),
		// enforceAssignedArtifact replaces this message-channel placeholder
		// with a blob reference to the bytes written above.
		Response: &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: "message", Bytes: 1},
	}, nil
}

func (artifactReapLauncher) Resume(context.Context, *driver.Engagement, string) (*envelope.Envelope, error) {
	return nil, fmt.Errorf("unexpected resume")
}

func requireGitForHarvestedArtifactReap(t *testing.T) {
	t.Helper()
	if os.Getenv("PEER_TEST_GIT_PRESENT") == "0" {
		t.Skip("PEER_TEST_GIT_PRESENT=0: harvested-artifact reap integration needs a temporary git worktree")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
}

func successfulArtifactHire(t *testing.T) (*engage.HireResult, string) {
	t.Helper()
	repo := gitTestRepo(t)
	t.Chdir(repo)

	result, err := engage.Hire(context.Background(), engage.HireOptions{
		Brief:          "write the assigned artifact",
		Seat:           "codex",
		ModelRequested: "test-model",
		RepoRoot:       repo,
		BeadRunner:     bead.NoopRunner{},
	}, artifactReapLauncher{})
	if err != nil {
		t.Fatalf("successful hire: %v", err)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("successful hire voices = %d, want 1", len(result.Voices))
	}
	voice := result.Voices[0]
	if voice.Failed || voice.Refused || voice.Envelope == nil || voice.Envelope.Response == nil {
		t.Fatalf("expected harvested successful voice, got %+v", voice)
	}
	if voice.Row == nil || voice.Row.State != "idle" {
		t.Fatalf("successful hire row = %+v, want idle", voice.Row)
	}
	artifact := voice.EngagementID + ".result"
	if got := gitRun(t, voice.Workdir, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none"); got != "?? "+artifact+"\n" {
		t.Fatalf("positive control: harvested artifact must be the sole untracked entry, got %q", got)
	}
	return result, repo
}

func TestReapEngagementWorktrees_HarvestedArtifactIsNotOperatorDirt(t *testing.T) {
	requireGitForHarvestedArtifactReap(t)
	result, repo := successfulArtifactHire(t)
	voice := result.Voices[0]

	reaped, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("reap successful hire: %v", err)
	}
	if reaped.Removed != 1 || reaped.Preserved != 0 || reaped.Skipped != 0 || len(reaped.Entries) != 1 {
		t.Fatalf("harvested-artifact reap = %+v, want one removal", reaped)
	}
	if reaped.Entries[0].Outcome != reaper.WorktreeReapRemoved {
		t.Fatalf("harvested-artifact outcome = %+v, want removed", reaped.Entries[0])
	}
	if _, err := os.Stat(voice.Workdir); !os.IsNotExist(err) {
		t.Fatalf("reaped successful hire worktree remains: %v", err)
	}
}

func TestReapEngagementWorktrees_PreservesArtifactAlongsideOperatorDirt(t *testing.T) {
	requireGitForHarvestedArtifactReap(t)
	result, repo := successfulArtifactHire(t)
	voice := result.Voices[0]
	operatorFile := filepath.Join(voice.Workdir, "operator-notes.md")
	if err := os.WriteFile(operatorFile, []byte("do not reap me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reaped, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("reap successful hire with operator dirt: %v", err)
	}
	if reaped.Removed != 0 || reaped.Preserved != 1 || reaped.Skipped != 0 || len(reaped.Entries) != 1 {
		t.Fatalf("operator-dirt reap = %+v, want one preservation", reaped)
	}
	if reaped.Entries[0].Outcome != reaper.WorktreeReapPreserved || !strings.Contains(reaped.Entries[0].Reason, "operator-notes.md") {
		t.Fatalf("operator dirt must remain visible in preservation reason, got %+v", reaped.Entries[0])
	}
	if _, err := os.Stat(operatorFile); err != nil {
		t.Fatalf("operator file lost during reap: %v", err)
	}
}

func TestReapEngagementWorktrees_PreservesChangedHarvestedArtifact(t *testing.T) {
	requireGitForHarvestedArtifactReap(t)
	result, repo := successfulArtifactHire(t)
	voice := result.Voices[0]
	artifact := filepath.Join(voice.Workdir, voice.EngagementID+".result")
	if err := os.WriteFile(artifact, []byte("changed after harvest\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reaped, err := reaper.ReapEngagementWorktrees(context.Background(), reaper.WorktreeReapOptions{RepoRoot: repo})
	if err != nil {
		t.Fatalf("reap changed harvested artifact: %v", err)
	}
	if reaped.Removed != 0 || reaped.Preserved != 1 || reaped.Skipped != 0 || len(reaped.Entries) != 1 {
		t.Fatalf("changed-artifact reap = %+v, want one preservation", reaped)
	}
	if reaped.Entries[0].Outcome != reaper.WorktreeReapPreserved || !strings.Contains(reaped.Entries[0].Reason, voice.EngagementID+".result") {
		t.Fatalf("changed artifact must remain visible in preservation reason, got %+v", reaped.Entries[0])
	}
	if got, err := os.ReadFile(artifact); err != nil || string(got) != "changed after harvest\n" {
		t.Fatalf("changed artifact lost during reap: %q, %v", got, err)
	}
}
