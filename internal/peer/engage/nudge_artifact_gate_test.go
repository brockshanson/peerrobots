// nudge_artifact_gate_test.go proves that nudge is under the same
// assigned-artifact contract ask/hire already carry, gated by
// artifactContractApplies exactly as invokeAsk/invokeHireVoice gate it,
// with the resume-correctness property preserved — the assigned-output
// preamble that leads a nudge turn's message lives in a durable
// content-addressed blob (read back off disk before the driver is ever
// called), never only in a transient in-memory string or a NudgeOptions
// field.
package engage

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func enforcedFSFence() fence.Profile {
	req := fence.MinimalRequest()
	profile := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		enforcement := fence.Honor
		if slat == fence.SlatFS {
			enforcement = fence.Enforced
		}
		profile[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: enforcement}
	}
	return profile
}

type artifactGateResumeLauncher struct {
	fakeLauncher
	writeArtifact   bool
	artifactContent string
	capturedMessage string
}

func (l *artifactGateResumeLauncher) Resume(_ context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	l.capturedMessage = msg
	if l.writeArtifact && e.Workdir != nil {
		content := l.artifactContent
		if content == "" {
			content = "resumed answer"
		}
		path := filepath.Join(*e.Workdir, e.EngagementID+".result")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return nil, err
		}
	}
	msgRef, err := blob.Write(filepath.Join(*e.Workdir, "msgblobs"), []byte("the message channel said this instead"))
	if err != nil {
		return nil, err
	}
	observed := e.ModelRequested
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(e.Seat),
		DriverTier:      string(l.Tier()),
		Status:          envelope.StatusSuccess,
		Continuation: envelope.Continuation{
			Kind:  e.Continuation.Kind,
			ID:    e.Continuation.ID,
			Scope: envelope.ScopeAnySession,
		},
		Model: envelope.Model{
			Requested:    e.ModelRequested,
			Observed:     &observed,
			Verification: envelope.Observed,
		},
		Usage:      envelope.Usage{Availability: envelope.UsageUnreported},
		Response:   &envelope.Response{SHA256: msgRef.SHA256, Store: blob.StoreName, BlobPath: msgRef.Path, Bytes: msgRef.Bytes},
		Fence:      enforcedFSFence(),
		FenceBasis: fence.BasisApplied,
		StartedAt:  "2026-09-07T00:00:00Z",
		EndedAt:    "2026-09-07T00:00:01Z",
	}, nil
}

func fsEnforcedNudgeRow(t *testing.T, id string) (*registry.Row, string) {
	t.Helper()
	root := t.TempDir()
	workdir := filepath.Join(root, "workdir")
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}
	continuation := "conversation-before"
	row := nudgeTestRow(id, "codex", &registry.ContinuationRef{
		Kind: "conversation", ID: &continuation, Scope: envelope.ScopeAnySession,
	}, &workdir)
	return row, workdir
}

func TestNudge_ArtifactContractApplies_MissingArtifactFailsLoud(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	row, _ := fsEnforcedNudgeRow(t, "eng_nudge_gate_missing")
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}

	launcher := &artifactGateResumeLauncher{fakeLauncher: fakeLauncher{seat: "codex"}}
	opts.ResolveLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}

	result, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if !result.Failed {
		t.Fatalf("expected the missing artifact to fail the turn loudly under fs Enforced, got failed=%v refused=%v env=%+v",
			result.Failed, result.Refused, result.Envelope)
	}
	if result.Envelope.Error == nil || result.Envelope.Error.Code != harvestOutputMissingCode {
		t.Fatalf("expected error.code %q, got %+v", harvestOutputMissingCode, result.Envelope.Error)
	}
}

func TestNudge_ArtifactContractApplies_WrittenArtifactHarvested(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	row, _ := fsEnforcedNudgeRow(t, "eng_nudge_gate_written")
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}

	launcher := &artifactGateResumeLauncher{
		fakeLauncher:    fakeLauncher{seat: "codex"},
		writeArtifact:   true,
		artifactContent: "the resumed turn's real answer",
	}
	opts.ResolveLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}

	result, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if result.Failed || result.Refused {
		t.Fatalf("expected a harvested success, got failed=%v refused=%v env=%+v", result.Failed, result.Refused, result.Envelope)
	}
	if result.Envelope.Response == nil {
		t.Fatal("expected a Response pointing at the artifact blob")
	}
	got, rerr := os.ReadFile(result.Envelope.Response.BlobPath)
	if rerr != nil {
		t.Fatalf("read response blob: %v", rerr)
	}
	if string(got) != "the resumed turn's real answer" {
		t.Fatalf("Response blob = %q, want the assigned artifact's content, not the message channel's", got)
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
	if data == nil || data["artifact_contract"] != "applied" {
		t.Fatalf("expected engagement_captured.data.artifact_contract == %q, got %v", "applied", data)
	}
	if _, has := data["message_blob_sha256"]; !has {
		t.Fatalf("expected message_blob_sha256 to be recorded as corroboration, got %v", data)
	}
}

func TestNudge_ResumeMessageCarriesPreambleFromDurableBlob(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	row, workdir := fsEnforcedNudgeRow(t, "eng_nudge_resume_correctness")
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}

	launcher := &artifactGateResumeLauncher{
		fakeLauncher:  fakeLauncher{seat: "codex"},
		writeArtifact: true,
	}
	opts.ResolveLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}

	if _, err := Nudge(context.Background(), row.EngagementID, "follow up", opts); err != nil {
		t.Fatalf("Nudge: %v", err)
	}

	wantPreamble := assignedArtifactPreamble(artifactPath(workdir, row.EngagementID))
	wantComposed := wantPreamble + "follow up"

	if launcher.capturedMessage != wantComposed {
		t.Fatalf("Resume received %q, want the preamble-composed message %q", launcher.capturedMessage, wantComposed)
	}

	hash := hashutil.SHA256Hex([]byte(wantComposed))
	blobPath := filepath.Join(opts.BlobRoot, "sha256", hash+".raw")
	onDisk, err := os.ReadFile(blobPath)
	if err != nil {
		t.Fatalf("expected the composed message durably blobbed at %s: %v", blobPath, err)
	}
	if string(onDisk) != wantComposed {
		t.Fatalf("blob content = %q, want %q", onDisk, wantComposed)
	}
}
