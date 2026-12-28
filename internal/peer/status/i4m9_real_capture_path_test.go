package status_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

type i4m9CaptureLauncher struct{ response *envelope.Response }

func (l *i4m9CaptureLauncher) Seat() driver.SeatID { return "codex" }
func (l *i4m9CaptureLauncher) Tier() driver.Tier   { return driver.TierProcess }

func (l *i4m9CaptureLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}

func (l *i4m9CaptureLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		enforcement := fence.Honor
		if slat == fence.SlatFS {
			enforcement = fence.Enforced
		}
		granted[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: enforcement}
	}
	return granted, nil
}

func (l *i4m9CaptureLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	if e.Workdir == nil {
		return nil, os.ErrInvalid
	}
	if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte("artifact\n"), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(*e.Workdir, "captured.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		return nil, err
	}
	one := int64(1)
	return &envelope.Envelope{
		EngagementID: e.EngagementID,
		Turn:         e.Turn,
		Seat:         string(e.Seat),
		DriverTier:   string(driver.TierProcess),
		Status:       envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(),
		Usage:        envelope.Usage{Availability: envelope.UsageReported, Input: &one, Output: &one},
		Response:     l.response,
	}, nil
}

func (l *i4m9CaptureLauncher) Resume(context.Context, *driver.Engagement, string) (*envelope.Envelope, error) {
	return nil, nil
}

func i4m9GitTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	i4m9RunGit(t, repo, "init", "-q")
	i4m9RunGit(t, repo, "config", "core.autocrlf", "false")
	i4m9RunGit(t, repo, "config", "user.email", "test@example.com")
	i4m9RunGit(t, repo, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	i4m9RunGit(t, repo, "add", "README.md")
	i4m9RunGit(t, repo, "commit", "-q", "-m", "initial")
	return repo
}

func i4m9RunGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v: %v\n%s", dir, args, err, out)
	}
	return string(out)
}

func TestHire_DefaultBaseRefRetainsCapturedDiffShape(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		detached             bool
		moveLaneBeforeResume bool
		moveRepoBeforeResume bool
	}{
		{name: "synchronous"},
		{name: "detached", detached: true},
		{name: "detached_lane_head_moves_before_resume", detached: true, moveLaneBeforeResume: true},
		{name: "detached_repo_head_moves_mid_hire", detached: true, moveRepoBeforeResume: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := i4m9GitTestRepo(t)
			root := t.TempDir()
			response, err := blob.Write(filepath.Join(root, "blobs"), []byte("provider message"))
			if err != nil {
				t.Fatal(err)
			}
			opts := engage.HireOptions{
				Brief:          "fixture capture",
				Seat:           "codex",
				ModelRequested: "fixture-model",
				RepoRoot:       repo,
				WorktreeRoot:   filepath.Join(root, "worktrees"),
				ArchiveRoot:    filepath.Join(root, "archive"),
				RegistryRoot:   filepath.Join(root, "registry"),
				BlobRoot:       filepath.Join(root, "blobs"),
				EnvelopeRoot:   filepath.Join(root, "envelopes"),
				LogDir:         filepath.Join(root, "events"),
				SessionID:      "fixture-session",
				RunID:          "fixture-run",
				Stderr:         io.Discard,
				BeadRunner:     bead.NoopRunner{},
			}
			base := strings.TrimSpace(i4m9RunGit(t, repo, "rev-parse", "HEAD"))
			launcher := &i4m9CaptureLauncher{response: &envelope.Response{SHA256: response.SHA256, Store: blob.StoreName, BlobPath: response.Path, Bytes: response.Bytes}}

			var result *engage.HireResult
			if !tc.detached {
				result, err = engage.Hire(context.Background(), opts, launcher)
				if err != nil {
					t.Fatalf("engage.Hire: %v", err)
				}
			} else {
				mint, mintErr := engage.MintHire(context.Background(), opts, launcher)
				if mintErr != nil || mint.Refused || mint.EngagementID == "" {
					t.Fatalf("MintHire = %+v, %v", mint, mintErr)
				}
				row, loadErr := registry.Load(opts.RegistryRoot, mint.EngagementID)
				if loadErr != nil {
					t.Fatalf("load minting row: %v", loadErr)
				}
				if row.BaseCommit != base {
					t.Fatalf("minting base_commit = %q, want %q", row.BaseCommit, base)
				}
				if tc.moveLaneBeforeResume {
					if writeErr := os.WriteFile(filepath.Join(mint.Workdir, "lane-head-moved.txt"), []byte("pre-resume work\n"), 0o644); writeErr != nil {
						t.Fatal(writeErr)
					}
					i4m9RunGit(t, mint.Workdir, "add", "lane-head-moved.txt")
					i4m9RunGit(t, mint.Workdir, "commit", "-q", "-m", "move lane HEAD before resume")
				}
				if tc.moveRepoBeforeResume {
					if writeErr := os.WriteFile(filepath.Join(repo, "repo-head-moved.txt"), []byte("unrelated\n"), 0o644); writeErr != nil {
						t.Fatal(writeErr)
					}
					i4m9RunGit(t, repo, "add", "repo-head-moved.txt")
					i4m9RunGit(t, repo, "commit", "-q", "-m", "move repo HEAD mid-hire")
				}
				result, err = engage.ResumeHire(context.Background(), mint.EngagementID, opts, launcher)
				if err != nil {
					t.Fatalf("ResumeHire: %v", err)
				}
			}

			if len(result.Voices) != 1 || !result.Voices[0].Capture.Captured {
				t.Fatalf("hire capture = %+v, want one captured voice", result.Voices)
			}
			voice := result.Voices[0]
			if voice.Envelope.DiffEmpty == nil || *voice.Envelope.DiffEmpty {
				t.Fatalf("diff_empty positive control = %v, want false after a real captured file", voice.Envelope.DiffEmpty)
			}

			report, queryErr := status.Query(status.Options{
				RegistryRoot: opts.RegistryRoot,
				EnvelopeRoot: opts.EnvelopeRoot,
				LogDir:       opts.LogDir,
				EngagementID: voice.EngagementID,
			})
			if queryErr != nil {
				t.Fatalf("status.Query: %v", queryErr)
			}
			wantAdded := 2
			if tc.moveLaneBeforeResume {
				wantAdded = 3
			}
			if got := report.Freshness; !got.EffectKnown || got.EffectAdded != wantAdded || got.EffectDeleted != 0 || got.EffectBasis != "base" {
				t.Fatalf("captured diff_shape = %+v, want +%d/-0 against base", got, wantAdded)
			}
			if tc.moveRepoBeforeResume {
				harvest, harvestErr := engage.HarvestParentHire(context.Background(), opts, voice.EngagementID)
				if harvestErr != nil {
					t.Fatalf("HarvestParentHire: %v", harvestErr)
				}
				if len(harvest.Voices) != 1 || harvest.Voices[0].Diffstat == nil {
					t.Fatalf("harvest voices = %+v, want one voice with a diffstat", harvest.Voices)
				}
				harvestedVoice := harvest.Voices[0]
				diffstat := harvestedVoice.Diffstat
				if harvestedVoice.CommitsAheadOfBase == nil || *harvestedVoice.CommitsAheadOfBase != 1 {
					t.Fatalf("harvest commits_ahead_of_base = %+v, want 1", harvestedVoice.CommitsAheadOfBase)
				}
				if diffstat.Files != 1 || diffstat.Insertions != report.Freshness.EffectAdded || diffstat.Deletions != report.Freshness.EffectDeleted {
					t.Fatalf("harvest diffstat = %+v, want status diff_shape +%d/-%d", diffstat, report.Freshness.EffectAdded, report.Freshness.EffectDeleted)
				}
				if harvest.BaseSource != "recorded" || harvest.BaseOID == nil || *harvest.BaseOID != base {
					t.Fatalf("harvest base = %+v, want the mint-time recorded base %s", harvest, base)
				}
			}
			if len(report.Snapshots) != 1 {
				t.Fatalf("status snapshots = %d, want one", len(report.Snapshots))
			}
			if outcome := report.Snapshots[0].Outcome; outcome == nil || !outcome.DiffEmptyKnown || outcome.DiffEmpty {
				t.Fatalf("status outcome diff_empty = %+v, want known false", outcome)
			}
			if detail := status.FormatDetail(report); !strings.Contains(detail, "diff_shape: +"+strconv.Itoa(wantAdded)+"/-0") || !strings.Contains(detail, "captured work") {
				t.Fatalf("status detail omitted captured diff shape:\n%s", detail)
			}
			raw, formatErr := status.FormatJSON(report)
			if formatErr != nil {
				t.Fatal(formatErr)
			}
			var jsonReport struct {
				Freshness struct {
					DiffAdded   *int   `json:"diff_added"`
					DiffDeleted *int   `json:"diff_deleted"`
					DiffBasis   string `json:"diff_basis"`
				} `json:"freshness"`
				Rows []struct {
					Outcome *struct {
						DiffEmpty *bool `json:"diff_empty"`
					} `json:"outcome"`
				} `json:"rows"`
			}
			if err := json.Unmarshal([]byte(raw), &jsonReport); err != nil {
				t.Fatalf("unmarshal status JSON: %v\n%s", err, raw)
			}
			if jsonReport.Freshness.DiffAdded == nil || *jsonReport.Freshness.DiffAdded != wantAdded || jsonReport.Freshness.DiffDeleted == nil || *jsonReport.Freshness.DiffDeleted != 0 || jsonReport.Freshness.DiffBasis != "base" {
				t.Fatalf("status JSON freshness = %+v, want +%d/-0 base", jsonReport.Freshness, wantAdded)
			}
			if len(jsonReport.Rows) != 1 || jsonReport.Rows[0].Outcome == nil || jsonReport.Rows[0].Outcome.DiffEmpty == nil || *jsonReport.Rows[0].Outcome.DiffEmpty {
				t.Fatalf("status JSON outcome = %+v, want one known false diff_empty", jsonReport.Rows)
			}
		})
	}
}

func TestRedispatchParentHireRetainsOriginalBaseCommitAndDiffShape(t *testing.T) {
	repo := i4m9GitTestRepo(t)
	root := t.TempDir()
	response, err := blob.Write(filepath.Join(root, "blobs"), []byte("provider message"))
	if err != nil {
		t.Fatal(err)
	}
	opts := engage.HireOptions{
		Brief:          "fixture redispatch capture",
		Seat:           "codex",
		ModelRequested: "fixture-model",
		Voices:         2,
		RepoRoot:       repo,
		WorktreeRoot:   filepath.Join(root, "worktrees"),
		ArchiveRoot:    filepath.Join(root, "archive"),
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		LogDir:         filepath.Join(root, "events"),
		SessionID:      "fixture-session",
		RunID:          "fixture-run",
		Stderr:         io.Discard,
		BeadRunner:     bead.NoopRunner{},
	}
	base := strings.TrimSpace(i4m9RunGit(t, repo, "rev-parse", "HEAD"))
	launcher := &i4m9CaptureLauncher{response: &envelope.Response{SHA256: response.SHA256, Store: blob.StoreName, BlobPath: response.Path, Bytes: response.Bytes}}
	mint, err := engage.MintHire(context.Background(), opts, launcher)
	if err != nil || len(mint.Voices) != 2 {
		t.Fatalf("MintHire = %+v, %v", mint, err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engage.KillParentHire(context.Background(), opts, events, mint.EngagementID, false); err != nil {
		t.Fatalf("KillParentHire: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "repo-head-moved.txt"), []byte("new parent head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	i4m9RunGit(t, repo, "add", "repo-head-moved.txt")
	i4m9RunGit(t, repo, "commit", "-q", "-m", "move repo HEAD before redispatch")
	redispatched, err := engage.RedispatchParentHire(context.Background(), opts, launcher, events, mint.EngagementID)
	if err != nil || len(redispatched.Voices) != 2 {
		t.Fatalf("RedispatchParentHire = %+v, %v", redispatched, err)
	}
	parent, err := registry.Load(opts.RegistryRoot, redispatched.ParentEngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if parent.BaseCommit != base {
		t.Fatalf("redispatched parent base_commit = %q, want original %q", parent.BaseCommit, base)
	}
	for _, minted := range redispatched.Voices {
		row, loadErr := registry.Load(opts.RegistryRoot, minted.EngagementID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if row.BaseCommit != base {
			t.Fatalf("redispatched voice %s base_commit = %q, want original %q", row.EngagementID, row.BaseCommit, base)
		}
	}
	voiceID := redispatched.Voices[0].EngagementID
	result, err := engage.ResumeHire(context.Background(), voiceID, opts, launcher)
	if err != nil || len(result.Voices) != 1 || !result.Voices[0].Capture.Captured {
		t.Fatalf("ResumeHire = %+v, %v", result, err)
	}
	report, err := status.Query(status.Options{RegistryRoot: opts.RegistryRoot, EnvelopeRoot: opts.EnvelopeRoot, LogDir: opts.LogDir, EngagementID: voiceID})
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Freshness; !got.EffectKnown || got.EffectAdded != 2 || got.EffectDeleted != 0 || got.EffectBasis != "base" {
		t.Fatalf("redispatched captured diff_shape = %+v, want +2/-0 against original base", got)
	}
	harvest, err := engage.HarvestParentHire(context.Background(), opts, redispatched.ParentEngagementID)
	if err != nil {
		t.Fatalf("HarvestParentHire: %v", err)
	}
	if harvest.FamilyKind != "parent" || harvest.BaseSource != "recorded" || harvest.BaseOID == nil || *harvest.BaseOID != base {
		t.Fatalf("parent harvest did not retain original recorded base: %+v", harvest)
	}
	var harvestedVoice *engage.HarvestVoice
	for i := range harvest.Voices {
		if harvest.Voices[i].EngagementID == voiceID {
			harvestedVoice = &harvest.Voices[i]
			break
		}
	}
	if harvestedVoice == nil || harvestedVoice.CommitsAheadOfBase == nil || *harvestedVoice.CommitsAheadOfBase != 1 {
		t.Fatalf("parent harvest commits_ahead_of_base = %+v, want captured voice at 1", harvestedVoice)
	}
	if harvestedVoice.Diffstat == nil || harvestedVoice.Diffstat.Files != 1 || harvestedVoice.Diffstat.Insertions != 2 || harvestedVoice.Diffstat.Deletions != 0 {
		t.Fatalf("parent harvest diffstat = %+v, want one captured +2/-0 file", harvestedVoice.Diffstat)
	}
}
