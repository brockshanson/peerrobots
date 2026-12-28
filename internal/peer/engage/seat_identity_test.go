package engage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type identityLauncher struct {
	*fakeLauncher
	identity driver.SeatIdentity
}

func (l *identityLauncher) SeatIdentity() driver.SeatIdentity { return l.identity }

func TestAskPersistsSelectedSeatIdentity(t *testing.T) {
	opts := testOpts(t, "record selected seat identity")
	sha := strings.Repeat("a", 64)
	version := "0.175.0"
	launcher := &identityLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version, Seat: "codex", DriverTier: "process", Status: envelope.StatusSuccess,
			Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("gpt-5.6-terra"), Usage: envelope.UnreportedUsage(),
			Response:  &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
			StartedAt: "2026-12-14T00:00:00Z", EndedAt: "2026-12-14T00:00:01Z",
		}},
		identity: driver.SeatIdentity{SHA256: &sha, Version: &version, AuthSource: "codex_home_login", Tier: driver.TierProcess},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Envelope.SeatSHA256 == nil || *result.Envelope.SeatSHA256 != sha || result.Envelope.SeatVersion == nil || *result.Envelope.SeatVersion != version || result.Envelope.AuthSource != "codex_home_login" {
		t.Fatalf("in-memory seat identity = %#v", result.Envelope)
	}
	raw, err := os.ReadFile(filepath.Join(opts.EnvelopeRoot, result.EngagementID, "1.json"))
	if err != nil {
		t.Fatalf("read durable envelope: %v", err)
	}
	var stored map[string]interface{}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("decode durable envelope: %v", err)
	}
	if stored["seat_sha256"] != sha || stored["seat_version"] != version || stored["auth_source"] != "codex_home_login" || stored["driver_tier"] != "process" {
		t.Fatalf("durable seat identity = %s", raw)
	}
}

func TestHirePersistsSelectedSeatIdentity(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	sha := strings.Repeat("b", 64)
	version := "0.175.0"
	launcher := &identityLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		identity:     driver.SeatIdentity{SHA256: &sha, Version: &version, AuthSource: "codex_home_login", Tier: driver.TierProcess},
	}
	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("Hire voices = %d, want 1", len(result.Voices))
	}
	env := result.Voices[0].Envelope
	if env.SeatSHA256 == nil || *env.SeatSHA256 != sha || env.SeatVersion == nil || *env.SeatVersion != version || env.AuthSource != "codex_home_login" {
		t.Fatalf("hire seat identity = %#v", env)
	}
}

type identityResumeLauncher struct {
	*echoResumeLauncher
	identity driver.SeatIdentity
}

func (l *identityResumeLauncher) SeatIdentity() driver.SeatIdentity { return l.identity }

func TestNudgePersistsSelectedSeatIdentity(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	workdir := filepath.Join(root, "persisted-worktree")
	priorID := "conversation-before"
	row := nudgeTestRow("eng_nudge_identity", "gemini", &registry.ContinuationRef{
		Kind: "conversation", ID: &priorID, Scope: envelope.ScopeAnySession,
	}, &workdir)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	sha := strings.Repeat("c", 64)
	version := "0.19.0"
	launcher := &identityResumeLauncher{
		echoResumeLauncher: &echoResumeLauncher{
			fakeLauncher: fakeLauncher{seat: "gemini", fsHonorOnly: true},
			nextID:       "conversation-after",
			response:     filepath.Join(root, "response text"),
		},
		identity: driver.SeatIdentity{SHA256: &sha, Version: &version, AuthSource: "scoped_home_oauth", Tier: driver.TierProcess},
	}
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return launcher, row.ModelRequested, row.EffortRequested, nil
	}
	result, err := Nudge(context.Background(), row.EngagementID, "continue", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	env := result.Envelope
	if env.SeatSHA256 == nil || *env.SeatSHA256 != sha || env.SeatVersion == nil || *env.SeatVersion != version || env.AuthSource != "scoped_home_oauth" {
		t.Fatalf("nudge seat identity = %#v", env)
	}
}

func TestAskFenceRefusalPersistsSeatIdentity(t *testing.T) {
	opts := testOpts(t, "refusal still records the selected seat")
	sha := strings.Repeat("d", 64)
	launcher := &identityLauncher{
		fakeLauncher: &fakeLauncher{
			seat:      "codex",
			fenceErr:  fence.Violation{Slat: fence.SlatLedger, Requested: "write", CeilingMode: "none"},
			fenceCeil: fence.Profile{},
		},
		identity: driver.SeatIdentity{SHA256: &sha, AuthSource: "codex_home_login", Tier: driver.TierProcess},
	}
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if !result.Refused || result.Envelope.SeatSHA256 == nil || *result.Envelope.SeatSHA256 != sha || result.Envelope.AuthSource != "codex_home_login" {
		t.Fatalf("fence-refusal seat identity = %#v", result)
	}
}

func TestAskInvokeErrorPreservesRedactedFailureEvidence(t *testing.T) {
	opts := testOpts(t, "retain the driver diagnostic if its contract breaks")
	const token = "github_pat_0123456789abcdefghijklmnopqrstuvwxyz"
	vendorLog := &envelope.VendorLog{SHA256: strings.Repeat("e", 64), Store: "test", BlobPath: "already-stored", Bytes: 12}
	launcher := &fakeLauncher{
		seat:      "codex",
		invokeEnv: &envelope.Envelope{VendorLog: vendorLog},
		invokeErr: errors.New("driver returned token=" + token),
	}
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Envelope.VendorLog != vendorLog || result.Envelope.Error == nil || strings.Contains(result.Envelope.Error.Message, token) || !strings.Contains(result.Envelope.Error.Message, "[REDACTED]") {
		t.Fatalf("invoke-error envelope lost or leaked failure evidence: %#v", result.Envelope)
	}
}

func TestHireInvokeErrorPreservesRedactedFailureEvidence(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	const token = "github_pat_0123456789abcdefghijklmnopqrstuvwxyz"
	vendorLog := &envelope.VendorLog{SHA256: strings.Repeat("f", 64), Store: "test", BlobPath: "already-stored", Bytes: 12}
	launcher := &fakeLauncher{
		seat:      "codex",
		invokeEnv: &envelope.Envelope{VendorLog: vendorLog},
		invokeErr: errors.New("driver returned token=" + token),
	}
	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("Hire voices = %d, want 1", len(result.Voices))
	}
	env := result.Voices[0].Envelope
	if env.VendorLog != vendorLog || env.Error == nil || strings.Contains(env.Error.Message, token) || !strings.Contains(env.Error.Message, "[REDACTED]") {
		t.Fatalf("invoke-error envelope lost or leaked failure evidence: %#v", env)
	}
}
