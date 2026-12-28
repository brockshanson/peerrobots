// scratch_artifact_test.go covers the scratch-directory contract
// (scratch-lands / nowhere-else / net-recorded / default-unchanged /
// detach-same-scratch) and the assigned-artifact contract (the
// missing/present-artifact pair plus its resume-path variant). Both sets
// guard against a vacuity lesson: "denied stays denied" is not evidence —
// every test here requires a positive artifact (file bytes, a persisted
// request string, a distinct blob's content) alongside the negative it
// rules out.
package engage

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestAsk_ScratchLands_ArtifactWrittenAndRecordedOnRow(t *testing.T) {
	opts := testOpts(t, "take a note")
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Refused || result.Failed {
		t.Fatalf("expected success, got refused=%v failed=%v env=%+v", result.Refused, result.Failed, result.Envelope)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.Workdir == nil || *row.Workdir == "" {
		t.Fatal("expected row.Workdir to be set to the minted scratch directory")
	}
	if launcher.capturedWorkdir == nil || *launcher.capturedWorkdir != *row.Workdir {
		t.Fatalf("expected the driver to receive the SAME Workdir the row recorded: capturedWorkdir=%v row.Workdir=%v",
			launcher.capturedWorkdir, row.Workdir)
	}

	artifactFile := filepath.Join(*row.Workdir, result.EngagementID+".result")
	data, err := os.ReadFile(artifactFile)
	if err != nil {
		t.Fatalf("expected assigned artifact at %s: %v", artifactFile, err)
	}
	if len(data) == 0 {
		t.Fatal("expected non-empty artifact bytes")
	}
}

func TestAsk_ScratchNowhereElse(t *testing.T) {
	opts := testOpts(t, "take a note")
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Refused || result.Failed {
		t.Fatalf("expected success, got refused=%v failed=%v", result.Refused, result.Failed)
	}

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(cwd, result.EngagementID+".result")); !os.IsNotExist(statErr) {
		t.Fatalf("artifact must not exist under the process cwd %s, stat err=%v", cwd, statErr)
	}
}

func TestAsk_NetRecorded_RequestedWidthPersists(t *testing.T) {
	opts := testOpts(t, "reach the network")
	opts.FenceRequest = DefaultAskRequest()
	opts.FenceRequest[fence.SlatNet] = "allow"
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.FenceRequest[fence.SlatNet] != "allow" {
		t.Fatalf("expected fence_request net=allow, got %q", row.FenceRequest[fence.SlatNet])
	}
}

func TestAsk_DefaultRequest_FSWorktreeNetDeny(t *testing.T) {
	opts := testOpts(t, "no flags given")
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.FenceRequest[fence.SlatFS] != "worktree" {
		t.Fatalf("expected default fs=worktree, got %q", row.FenceRequest[fence.SlatFS])
	}
	if row.FenceRequest[fence.SlatNet] != "deny" {
		t.Fatalf("expected default net=deny, got %q", row.FenceRequest[fence.SlatNet])
	}
}

type briefDrivenLauncher struct {
	seat driver.SeatID
}

func (l *briefDrivenLauncher) Seat() driver.SeatID { return l.seat }
func (l *briefDrivenLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (l *briefDrivenLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}
func (l *briefDrivenLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, s := range fence.AllSlats {
		enforcement := fence.Honor
		if s == fence.SlatFS {
			enforcement = fence.Enforced
		}
		granted[s] = fence.SlatProfile{Mode: req[s], Enforcement: enforcement}
	}
	return granted, nil
}
func (l *briefDrivenLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(l.seat),
		DriverTier:      string(driver.TierProcess),
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("test-model"),
		Usage:           envelope.UnreportedUsage(),
		StartedAt:       now,
		EndedAt:         now,
	}
	if e.Workdir != nil && *e.Workdir != "" {
		path := filepath.Join(*e.Workdir, e.EngagementID+".result")
		if strings.Contains(brief, path) {
			if err := os.WriteFile(path, []byte("compliant artifact"), 0o644); err != nil {
				return nil, err
			}
		}
	}
	return env, nil
}
func (l *briefDrivenLauncher) Resume(context.Context, *driver.Engagement, string) (*envelope.Envelope, error) {
	return nil, nil
}

func TestAsk_DetachResume_SameScratchDir(t *testing.T) {
	opts := testOpts(t, "start, then resume")
	launcher := &briefDrivenLauncher{seat: "codex"}

	mintResult, err := MintAsk(opts, launcher)
	if err != nil {
		t.Fatalf("MintAsk: %v", err)
	}
	if mintResult.Refused {
		t.Fatalf("unexpected refusal: %+v", mintResult.Envelope)
	}
	rowAfterMint, err := registry.Load(opts.RegistryRoot, mintResult.EngagementID)
	if err != nil {
		t.Fatalf("load row after mint: %v", err)
	}
	if rowAfterMint.Workdir == nil || *rowAfterMint.Workdir == "" {
		t.Fatal("expected MintAsk to have minted and persisted a scratch dir")
	}
	mintedDir := *rowAfterMint.Workdir

	result, err := ResumeAsk(context.Background(), mintResult.EngagementID, opts, launcher)
	if err != nil {
		t.Fatalf("ResumeAsk: %v", err)
	}
	if result.Failed || result.Refused {
		t.Fatalf("expected success (preamble must survive resume), got failed=%v refused=%v env=%+v",
			result.Failed, result.Refused, result.Envelope)
	}

	rowAfterResume, err := registry.Load(opts.RegistryRoot, mintResult.EngagementID)
	if err != nil {
		t.Fatalf("load row after resume: %v", err)
	}
	if rowAfterResume.Workdir == nil || *rowAfterResume.Workdir != mintedDir {
		t.Fatalf("expected the resumed invocation to use the SAME scratch dir minted at prepare time: minted=%q afterResume=%v",
			mintedDir, rowAfterResume.Workdir)
	}
}

func TestAsk_MissingArtifact_FailsLoudly(t *testing.T) {
	opts := testOpts(t, "answer inline only")
	env := successEnvelope(t) // carries a non-empty message-channel Response
	launcher := &fakeLauncher{seat: "codex", invokeEnv: env, skipArtifactWrite: true}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if !result.Failed {
		t.Fatalf("expected a failure result, got %+v", result)
	}
	if result.Envelope.Status != envelope.StatusError {
		t.Fatalf("expected StatusError, got %s", result.Envelope.Status)
	}
	if result.Envelope.Error == nil || result.Envelope.Error.Code != harvestOutputMissingCode {
		t.Fatalf("expected error.code %q, got %+v", harvestOutputMissingCode, result.Envelope.Error)
	}
	if result.Envelope.Response != nil {
		t.Fatalf("expected no Response on a missing-artifact failure, got %+v", result.Envelope.Response)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	wantPath := artifactPath(*row.Workdir, result.EngagementID)
	if !strings.Contains(result.Envelope.Error.Message, wantPath) {
		t.Fatalf("expected error message to name the assigned artifact path %q, got %q", wantPath, result.Envelope.Error.Message)
	}
}

func TestAsk_PresentArtifact_BlobbedContentIsTheArtifactNotTheMessage(t *testing.T) {
	opts := testOpts(t, "write distinct content")
	messageRef, err := blob.Write(t.TempDir(), []byte("MESSAGE CHANNEL TEXT"))
	if err != nil {
		t.Fatalf("write message blob: %v", err)
	}
	env := &envelope.Envelope{
		Status:       envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(),
		Usage:        envelope.UnreportedUsage(),
		Response:     &envelope.Response{SHA256: messageRef.SHA256, Store: blob.StoreName, BlobPath: messageRef.Path, Bytes: messageRef.Bytes},
	}
	launcher := &fakeLauncher{seat: "codex", invokeEnv: env, artifactContent: []byte("ARTIFACT FILE CONTENT")}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Refused || result.Failed {
		t.Fatalf("expected success, got refused=%v failed=%v env=%+v", result.Refused, result.Failed, result.Envelope)
	}
	if result.Envelope.Response == nil {
		t.Fatal("expected a Response on success")
	}
	got, err := os.ReadFile(result.Envelope.Response.BlobPath)
	if err != nil {
		t.Fatalf("read final response blob: %v", err)
	}
	if string(got) != "ARTIFACT FILE CONTENT" {
		t.Fatalf("expected the final Response to be the ARTIFACT's content, got %q (message channel carried %q)", got, "MESSAGE CHANNEL TEXT")
	}

	events := readEvents(t, opts.LogDir)
	var captured map[string]interface{}
	for _, e := range events {
		if e["event_type"] == "engagement_captured" {
			captured = e
		}
	}
	if captured == nil {
		t.Fatal("expected an engagement_captured event")
	}
	data, _ := captured["data"].(map[string]interface{})
	if data == nil || data["message_blob_sha256"] != messageRef.SHA256 {
		t.Fatalf("expected engagement_captured.data.message_blob_sha256 == %q, got %v", messageRef.SHA256, data)
	}
}
