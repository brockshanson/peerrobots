package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type nudgeRootLauncher struct {
	detachTestLauncher
	message  string
	calls    int
	received driver.Engagement
}

const nudgeRootAnswer = "assigned follow-up answer\n"

func (l *nudgeRootLauncher) Resume(_ context.Context, e *driver.Engagement, message string) (*envelope.Envelope, error) {
	l.calls++
	l.message = message
	l.received = *e
	if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte(nudgeRootAnswer), 0600); err != nil {
		return nil, err
	}
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn,
		Seat: string(e.Seat), DriverTier: string(l.Tier()), Status: envelope.StatusSuccess,
		Continuation: envelope.Continuation{Kind: e.Continuation.Kind, ID: e.Continuation.ID, Scope: envelope.ScopeAnySession},
		Model:        envelope.UnverifiedModel(e.ModelRequested), Usage: envelope.UnreportedUsage(),
		StartedAt: "2026-10-13T00:00:00Z", EndedAt: "2026-10-13T00:00:01Z",
	}, nil
}

func TestRunNudgeBlobRootOverride(t *testing.T) { checkRunNudgeBlobRoot(t, true) }
func TestRunNudgeBlobRootDefault(t *testing.T)  { checkRunNudgeBlobRoot(t, false) }

func TestRunNudgeHireProvidesCaptureRepoRoot(t *testing.T) {
	cwd := newTempGitRepoSubdir(t)
	chdirT(t, cwd)
	root := t.TempDir()
	regRoot := filepath.Join(root, "registry")
	t.Setenv("PEER_REGISTRY_ROOT", regRoot)
	workdir := filepath.Join(root, "workdir")
	if err := os.MkdirAll(workdir, 0o700); err != nil {
		t.Fatal(err)
	}
	continuation := "fixture-session"
	row := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion, EngagementID: "eng_nudge_hire_root", Name: "nudge-hire-root", Verb: "hire", Seat: "codex", DriverTier: "process", Tenure: "resumable", Integration: "none",
		State: registry.StateIdle, Turns: 1, ModelRequested: "fixture-model", Workdir: &workdir,
		Continuation: &registry.ContinuationRef{Kind: "thread", ID: &continuation, Scope: envelope.ScopeAnySession},
		Fence:        fence.Profile{}, FenceBasis: fence.BasisApplied,
	}
	if err := registry.Create(regRoot, row); err != nil {
		t.Fatal(err)
	}
	old := runNudgeEngagement
	t.Cleanup(func() { runNudgeEngagement = old })
	var captured engage.NudgeOptions
	runNudgeEngagement = func(_ context.Context, id, message string, opts engage.NudgeOptions) (*engage.AskResult, error) {
		if id != row.EngagementID || message != "continue" {
			t.Fatalf("nudge args id=%q message=%q", id, message)
		}
		captured = opts
		return nil, errors.New("stop after CLI option wiring")
	}
	stdout, stderr := withFakeStdio(t, root, "")
	if got := runNudge([]string{row.EngagementID, "continue"}, stdout, stderr); got != exitTransactionError {
		t.Fatalf("exit=%d, want transaction error", got)
	}
	wantRepoRoot, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(cwd)))
	if err != nil {
		t.Fatal(err)
	}
	if captured.RepoRoot != wantRepoRoot || captured.BaseRef != "" {
		t.Fatalf("capture options repo=%q base=%q, want repo=%q base=empty", captured.RepoRoot, captured.BaseRef, wantRepoRoot)
	}
}

func checkRunNudgeBlobRoot(t *testing.T, override bool) {
	t.Helper()
	cwd := newTempGitRepoSubdir(t)
	chdirT(t, cwd)
	root := t.TempDir()
	workdir := filepath.Join(root, "workdir")
	if err := os.MkdirAll(workdir, 0700); err != nil {
		t.Fatal(err)
	}
	regRoot := filepath.Join(root, "registry")
	envRoot := filepath.Join(root, "envelopes")
	t.Setenv("PEER_REGISTRY_ROOT", regRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", envRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))
	repoRoot := filepath.Dir(filepath.Dir(cwd))
	repoRoot, _ = filepath.EvalSymlinks(repoRoot)
	selected := filepath.Join(repoRoot, ".peerrobots", "blobs")
	t.Setenv("PEER_BLOB_ROOT", "")
	if override {
		selected = filepath.Join(root, "selected-blobs")
		t.Setenv("PEER_BLOB_ROOT", selected)
	}
	priorID := "fixture-session"
	launcher := &nudgeRootLauncher{}
	granted, err := launcher.Fence(engage.DefaultAskRequest())
	if err != nil {
		t.Fatal(err)
	}
	row := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion, EngagementID: "eng_nudge_blob_root", Name: "nudge-root", Verb: "ask", Seat: "codex", DriverTier: "process", Tenure: "resumable", Integration: "none",
		State: registry.StateIdle, Turns: 1, ModelRequested: "fixture-model", Workdir: &workdir,
		Continuation: &registry.ContinuationRef{Kind: "thread", ID: &priorID, Scope: envelope.ScopeAnySession},
		Fence:        granted, FenceBasis: fence.BasisApplied,
	}
	if err := registry.Create(regRoot, row); err != nil {
		t.Fatal(err)
	}
	old := runNudgeEngagement
	t.Cleanup(func() { runNudgeEngagement = old })
	var captured engage.NudgeOptions
	runNudgeEngagement = func(ctx context.Context, id, message string, opts engage.NudgeOptions) (*engage.AskResult, error) {
		captured = opts
		opts.ResolveLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
			if seat != row.Seat || model != row.ModelRequested {
				t.Fatalf("resolver seat=%s model=%s", seat, model)
			}
			return launcher, model, effort, nil
		}
		return engage.Nudge(ctx, id, message, opts)
	}
	out, errout := withFakeStdio(t, root, "")
	const message = "follow up ' $()\nwithout rewriting bytes"
	if code := runNudge([]string{row.EngagementID, message}, out, errout); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	if launcher.calls != 1 {
		t.Fatalf("Resume calls=%d", launcher.calls)
	}
	if e := launcher.received; e.EngagementID != row.EngagementID || e.Turn != 2 || e.Continuation == nil || e.Continuation.Kind != row.Continuation.Kind || e.Continuation.ID == nil || *e.Continuation.ID != priorID {
		t.Fatalf("fake received wrong continuation or turn: %+v", e)
	}
	if captured.RegistryRoot != regRoot || captured.EnvelopeRoot != envRoot {
		t.Fatalf("other roots changed: %+v", captured)
	}
	artPath := filepath.Join(workdir, row.EngagementID+".result")
	if !strings.HasPrefix(launcher.message, "ASSIGNED OUTPUT PATH") || !strings.Contains(launcher.message, artPath) || !strings.HasSuffix(launcher.message, "Everything below this line is the actual request.\n\n"+message) {
		t.Fatalf("composed message=%q", launcher.message)
	}
	h := sha256.Sum256([]byte(launcher.message))
	briefPath := filepath.Join(selected, "sha256", hex.EncodeToString(h[:])+".raw")
	if got := readFile(t, briefPath); got != launcher.message {
		t.Fatalf("durable follow-up=%q provider=%q", got, launcher.message)
	}
	env, err := envelope.LoadLatest(envRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if env.Turn != 2 || env.Response == nil {
		t.Fatalf("harvested=%+v", env)
	}
	answerHash := sha256.Sum256([]byte(nudgeRootAnswer))
	wantSHA := hex.EncodeToString(answerHash[:])
	wantPath := filepath.Join(selected, "sha256", wantSHA+".raw")
	if env.Response.BlobPath != wantPath || env.Response.SHA256 != wantSHA || env.Response.Bytes != int64(len(nudgeRootAnswer)) || env.Response.Store != blob.StoreName {
		t.Fatalf("response ref=%+v want path=%s", env.Response, wantPath)
	}
	if got := readFile(t, env.Response.BlobPath); got != nudgeRootAnswer {
		t.Fatalf("blob bytes=%q", got)
	}
	if !strings.Contains(readFile(t, out.Name()), nudgeRootAnswer) {
		t.Fatal("CLI did not print harvested answer")
	}
	persisted, err := registry.Load(regRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.State != registry.StateIdle || persisted.Turns != 2 || persisted.Continuation == nil || *persisted.Continuation.ID != priorID {
		t.Fatalf("follow-up row=%+v", persisted)
	}
	if override {
		if _, err := os.Stat(blob.DefaultRoot); !os.IsNotExist(err) {
			t.Fatalf("default blob store exists or inaccessible: %v", err)
		}
	} else if _, err := os.Stat(filepath.Join(cwd, blob.DefaultRoot)); !os.IsNotExist(err) {
		t.Fatalf("default split into subdirectory: %v", err)
	}
}
