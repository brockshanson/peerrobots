package engage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestDumpArtifactsForConformance(t *testing.T) {
	if os.Getenv("PEER_CONFORMANCE_DUMP") != "1" {
		return
	}

	happyRoot := requireEnv(t, "PEER_CONFORMANCE_HAPPY_DIR")
	runHappyPathDump(t, happyRoot)

	refusalRoot := requireEnv(t, "PEER_CONFORMANCE_REFUSAL_DIR")
	runFenceRefusalDump(t, refusalRoot)

	mintRoot := requireEnv(t, "PEER_CONFORMANCE_MINT_DIR")
	runMintTimeDump(t, mintRoot)

	promoteRoot := requireEnv(t, "PEER_CONFORMANCE_PROMOTE_DIR")
	runPromoteDump(t, promoteRoot)
}

func requireEnv(t *testing.T, key string) string {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		t.Fatalf("%s must be set when PEER_CONFORMANCE_DUMP=1", key)
	}
	return v
}

func runHappyPathDump(t *testing.T, root string) {
	t.Helper()
	opts := AskOptions{
		Request:        "conformance dump: happy path",
		Seat:           "codex",
		ModelRequested: "gpt-5.6-terra",
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		LogDir:         filepath.Join(root, "events"),
		SessionID:      "conformance-session",
		RunID:          "conformance-run-happy",
	}
	observed := "gpt-5.6-terra"
	source := "test"
	responsePath := filepath.Join(root, "response.raw")
	if err := os.WriteFile(responsePath, []byte("conformance response"), 0o644); err != nil {
		t.Fatalf("write response fixture: %v", err)
	}
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "thread", ID: strPtr("th_conformance"), Scope: envelope.ScopeAnySession},
			Model:           envelope.Model{Requested: "gpt-5.6-terra", Observed: &observed, Verification: envelope.Observed, Source: &source},
			Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(11), Output: int64Ptr(7)},
			Response:        &envelope.Response{SHA256: strings.Repeat("a", 64), Store: "test", BlobPath: responsePath, Bytes: 21},
			StartedAt:       "2026-08-06T00:00:00Z",
			EndedAt:         "2026-08-06T00:00:01Z",
		},
	}
	if _, err := Ask(context.Background(), opts, launcher); err != nil {
		t.Fatalf("happy-path dump: Ask returned error: %v", err)
	}
}

func runFenceRefusalDump(t *testing.T, root string) {
	t.Helper()
	opts := AskOptions{
		Request:        "conformance dump: fence refusal",
		Seat:           "codex",
		ModelRequested: "gpt-5.6-terra",
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		LogDir:         filepath.Join(root, "events"),
		SessionID:      "conformance-session",
		RunID:          "conformance-run-refusal",
	}
	req := fence.MinimalRequest()
	req[fence.SlatLedger] = "write"
	ceiling := fence.Ceiling{
		fence.SlatFS:       {Mode: "readonly", Enforcement: fence.Enforced},
		fence.SlatLedger:   {Mode: "none", Enforcement: fence.Enforced},
		fence.SlatNet:      {Mode: "deny", Enforcement: fence.Enforced},
		fence.SlatServices: {Mode: "deny", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt},
		fence.SlatSecrets:  {Mode: "inherit", Enforcement: fence.Honor, HonorReason: fence.ReasonUnset},
	}
	ceilingProfile, violation := fence.Grant(req, ceiling)
	if violation == nil {
		t.Fatal("expected fence.Grant to report a violation for this fixture")
	}
	opts.FenceRequest = req

	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  violation,
		fenceCeil: ceilingProfile,
	}
	if _, err := Ask(context.Background(), opts, launcher); err != nil {
		t.Fatalf("fence-refusal dump: Ask returned error: %v", err)
	}
}

func runMintTimeDump(t *testing.T, root string) {
	t.Helper()
	opts := AskOptions{
		Request:        "conformance dump: mint-time row",
		Seat:           "codex",
		ModelRequested: "gpt-5.6-terra",
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		LogDir:         filepath.Join(root, "events"),
		SessionID:      "conformance-session",
		RunID:          "conformance-run-mint",
	}
	observed := "gpt-5.6-terra"
	source := "test"
	responsePath := filepath.Join(root, "response.raw")
	if err := os.WriteFile(responsePath, []byte("conformance response"), 0o644); err != nil {
		t.Fatalf("write response fixture: %v", err)
	}
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "thread", ID: strPtr("th_mint"), Scope: envelope.ScopeAnySession},
			Model:           envelope.Model{Requested: "gpt-5.6-terra", Observed: &observed, Verification: envelope.Observed, Source: &source},
			Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(3), Output: int64Ptr(1)},
			Response:        &envelope.Response{SHA256: strings.Repeat("b", 64), Store: "test", BlobPath: responsePath, Bytes: 21},
			StartedAt:       "2026-08-06T00:00:00Z",
			EndedAt:         "2026-08-06T00:00:01Z",
		},
	}

	var snapshot *registry.Row
	opts.mintSnapshot = func(row registry.Row) {
		r := row
		snapshot = &r
	}

	if _, err := Ask(context.Background(), opts, launcher); err != nil {
		t.Fatalf("mint-time dump: Ask returned error: %v", err)
	}
	if snapshot == nil {
		t.Fatal("mint-time dump: mintSnapshot was never called")
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mint-time dump: mkdir root: %v", err)
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		t.Fatalf("mint-time dump: marshal snapshot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "mint-row.json"), data, 0o644); err != nil {
		t.Fatalf("mint-time dump: write snapshot: %v", err)
	}
}

func runPromoteDump(t *testing.T, root string) {
	t.Helper()
	opts := AskOptions{
		Request:        "conformance dump: promote source",
		Seat:           "codex",
		ModelRequested: "gpt-5.6-terra",
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		LogDir:         filepath.Join(root, "events"),
		SessionID:      "conformance-session",
		RunID:          "conformance-run-promote",
	}
	observed := "gpt-5.6-terra"
	source := "test"
	responsePath := filepath.Join(root, "response.raw")
	if err := os.WriteFile(responsePath, []byte("conformance response"), 0o644); err != nil {
		t.Fatalf("write response fixture: %v", err)
	}
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "thread", ID: strPtr("th_promote"), Scope: envelope.ScopeAnySession},
			Model:           envelope.Model{Requested: "gpt-5.6-terra", Observed: &observed, Verification: envelope.Observed, Source: &source},
			Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(2), Output: int64Ptr(1)},
			Response:        &envelope.Response{SHA256: strings.Repeat("c", 64), Store: "test", BlobPath: responsePath, Bytes: 21},
			StartedAt:       "2026-08-06T00:00:00Z",
			EndedAt:         "2026-08-06T00:00:01Z",
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("promote dump: seeding Ask returned error: %v", err)
	}

	promoted, err := Promote(result.EngagementID, PromoteOptions{RegistryRoot: opts.RegistryRoot, BeadID: "PeerRobots-conformance-dump"})
	if err != nil {
		t.Fatalf("promote dump: Promote returned error: %v", err)
	}

	data, err := json.MarshalIndent(promoted, "", "  ")
	if err != nil {
		t.Fatalf("promote dump: marshal promoted row: %v", err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("promote dump: mkdir root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "promoted-row.json"), data, 0o644); err != nil {
		t.Fatalf("promote dump: write promoted row: %v", err)
	}
}
