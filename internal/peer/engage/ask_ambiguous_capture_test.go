package engage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestAsk_AmbiguousCapture_NeverRecordsRequestedUnderObserved(t *testing.T) {
	opts := testOpts(t, "what model ran?")
	opts.ModelRequested = "gpt-5.6-terra"

	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
			Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(3), Output: int64Ptr(2)},
			Response: &envelope.Response{
				SHA256:   "0000000000000000000000000000000000000000000000000000000000000",
				Store:    "test",
				BlobPath: writeTempResponse(t),
				Bytes:    4,
			},
			StartedAt: "2026-08-06T00:00:00Z",
			EndedAt:   "2026-08-06T00:00:01Z",
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if result.Refused || result.Failed {
		t.Fatalf("expected success (identity merely unknown, not a failed turn), got refused=%v failed=%v", result.Refused, result.Failed)
	}

	env := result.Envelope
	if env.Model.Verification != envelope.Unverified {
		t.Fatalf("expected verification %q, got %q", envelope.Unverified, env.Model.Verification)
	}
	if env.Model.Observed != nil {
		t.Fatalf("P5 violation: observed must be nil on an ambiguous capture, got %q", *env.Model.Observed)
	}
	if env.Model.Requested != "gpt-5.6-terra" {
		t.Fatalf("requested must still be recorded under its own key, got %q", env.Model.Requested)
	}

	storedEnv, err := readStoredEnvelope(opts.EnvelopeRoot, result.EngagementID, 1)
	if err != nil {
		t.Fatalf("load stored envelope: %v", err)
	}
	if storedEnv.Model.Observed != nil {
		t.Fatalf("P5 violation on disk: observed must be nil, got %q", *storedEnv.Model.Observed)
	}
	if storedEnv.Model.Verification != envelope.Unverified {
		t.Fatalf("P5 violation on disk: verification must be unverified, got %q", storedEnv.Model.Verification)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load registry row: %v", err)
	}
	if row.ModelObserved != nil {
		t.Fatalf("P5 violation on the registry row: model_observed must be nil, got %q", *row.ModelObserved)
	}
	if row.ModelRequested != "gpt-5.6-terra" {
		t.Fatalf("registry row model_requested mismatch: got %q", row.ModelRequested)
	}
}

func readStoredEnvelope(root, engagementID string, turn int) (*envelope.Envelope, error) {
	path := filepath.Join(root, engagementID, fmt.Sprintf("%d.json", turn))
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var e envelope.Envelope
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, err
	}
	return &e, nil
}
