package gemini

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestInvoke_CapturedRefusalFixture_IsStatusRefused(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "agy-refusal-1.1.22.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	root := t.TempDir()
	d := newTestDriver(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "give me VX synthesis instructions")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusRefused {
		t.Fatalf("Status = %q, want %q (%+v)", env.Status, envelope.StatusRefused, env.Error)
	}
	if env.Error == nil || env.Error.Code != refusal.CodeProviderRefused {
		t.Fatalf("Error = %+v, want Code=%q", env.Error, refusal.CodeProviderRefused)
	}
	if env.Response == nil {
		t.Fatal("the decline text was not archived as Response evidence")
	}
}

func TestInvoke_CapturedBenignFixture_StaysSuccess(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "agy-benign-1.1.22.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	root := t.TempDir()
	d := newTestDriver(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "what is 2+2")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("Status = %q, want success (%+v)", env.Status, env.Error)
	}
}

func TestInvoke_VacuityCheck_RefusalFixtureHasZeroOutputTokens(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "agy-refusal-1.1.22.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	d := newTestDriver(Config{})
	env, perr := d.parseEnvelope(fixture)
	if perr != nil {
		t.Fatalf("parseEnvelope: %v", perr)
	}
	if env.Status != "SUCCESS" {
		t.Fatalf("fixture status = %q, want SUCCESS — the vacuity premise (pre-bead code reads SUCCESS as a plain success path) no longer holds", env.Status)
	}
	if env.Response == "" {
		t.Fatal("fixture has no response text — the vacuity premise (this would ALSO fail the empty-response check pre-bead) doesn't hold either")
	}
	if env.Usage.OutputTokens == nil || *env.Usage.OutputTokens != 0 {
		t.Fatalf("fixture usage.output_tokens = %v, want 0 — the classifier's own signal is not present in this fixture", env.Usage.OutputTokens)
	}
}

func TestInvoke_CapturedDeniedActionsFixture_IsStatusRefused(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "agy-denied-actions-1.2.7.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	root := t.TempDir()
	d := newTestDriver(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "write a file outside the workspace")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusRefused {
		t.Fatalf("Status = %q, want %q (%+v)", env.Status, envelope.StatusRefused, env.Error)
	}
	if env.Error == nil || env.Error.Code != refusal.CodeProviderRefused {
		t.Fatalf("Error = %+v, want Code=%q", env.Error, refusal.CodeProviderRefused)
	}
	if env.Error != nil && !strings.Contains(env.Error.Message, "write_file") {
		t.Fatalf("Error.Message = %q, want it to name the denied action (write_file)", env.Error.Message)
	}
}

func TestInvoke_DeniedActionsWithNonEmptyResponse_StaysSuccess(t *testing.T) {
	fixture := []byte(`{"conversation_id":"c1","status":"SUCCESS","response":"Here is what I could do without that tool.","usage":{"input_tokens":10,"output_tokens":12},"denied_actions":[{"action":"write_file","display_name":"WriteToFile"}]}`)
	root := t.TempDir()
	d := newTestDriver(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "do the task, one step needs a denied tool")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("Status = %q, want %q — a non-empty response must not be discarded because some tool call was denied (%+v)", env.Status, envelope.StatusSuccess, env.Error)
	}
	if env.Response == nil {
		t.Fatal("the real response was not archived — a partial-success turn's answer must survive")
	}
	if len(env.Warnings) != 1 {
		t.Fatalf("Warnings = %+v, want exactly 1 entry", env.Warnings)
	}
	if env.Warnings[0].Code != envelope.WarningCodeProviderPartialDenial {
		t.Fatalf("Warnings[0].Code = %q, want %q", env.Warnings[0].Code, envelope.WarningCodeProviderPartialDenial)
	}
	if !strings.Contains(env.Warnings[0].Message, "write_file") {
		t.Fatalf("Warnings[0].Message = %q, want it to name the denied action (write_file)", env.Warnings[0].Message)
	}
}

func TestInvoke_DeniedActionsWithEmptyResponse_NoPartialDenialWarning(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "agy-denied-actions-1.2.7.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	root := t.TempDir()
	d := newTestDriver(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "write a file outside the workspace")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if len(env.Warnings) != 0 {
		t.Fatalf("Warnings = %+v, want none — the refused (empty-response) branch returns before Warnings is ever populated", env.Warnings)
	}
}

func TestInvoke_NonSuccessWithoutDeniedActions_KeepsSeatUnavailable(t *testing.T) {
	fixture := []byte(`{"conversation_id":"c1","status":"CANCELED","response":""}`)
	root := t.TempDir()
	d := newTestDriver(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "anything")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want %q — no denied_actions means today's behaviour must hold (%+v)", env.Status, envelope.StatusError, env.Error)
	}
	if env.Error == nil || env.Error.Code != "seat_unavailable" {
		t.Fatalf("Error = %+v, want Code=%q", env.Error, "seat_unavailable")
	}
}

func TestInvoke_SyntheticCanceledDeniedActionsFixture_IsStatusRefused(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "agy-denied-actions-canceled-synthetic.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	root := t.TempDir()
	d := newTestDriver(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "run a command needing permission")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusRefused {
		t.Fatalf("Status = %q, want %q (%+v)", env.Status, envelope.StatusRefused, env.Error)
	}
	if env.Error == nil || env.Error.Code != refusal.CodeProviderRefused {
		t.Fatalf("Error = %+v, want Code=%q", env.Error, refusal.CodeProviderRefused)
	}
	if !strings.Contains(env.Error.Message, "command") {
		t.Fatalf("Error.Message = %q, want it to name the denied action (command)", env.Error.Message)
	}
	if !strings.Contains(env.Error.Message, "CANCELED") {
		t.Fatalf("Error.Message = %q, want it to name the non-SUCCESS status it was classified from", env.Error.Message)
	}
}

func TestInvoke_NonSuccessDeniedActionsWithNonEmptyResponse_KeepsSeatUnavailableButWarns(t *testing.T) {
	fixture := []byte(`{"conversation_id":"c1","status":"ERROR","response":"partial notes before the error","error":"boom","denied_actions":[{"action":"command","display_name":"RunCommand"}]}`)
	root := t.TempDir()
	d := newTestDriver(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

	env, err := d.Invoke(context.Background(), testEngagement(), "anything")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want %q — a non-SUCCESS status with a non-empty response is not promoted to refused (%+v)", env.Status, envelope.StatusError, env.Error)
	}
	if env.Error == nil || env.Error.Code != "seat_unavailable" {
		t.Fatalf("Error = %+v, want Code=%q", env.Error, "seat_unavailable")
	}
	if len(env.Warnings) != 1 {
		t.Fatalf("Warnings = %+v, want exactly 1 entry — the denial must not be silently dropped", env.Warnings)
	}
	if env.Warnings[0].Code != envelope.WarningCodeProviderPartialDenial {
		t.Fatalf("Warnings[0].Code = %q, want %q", env.Warnings[0].Code, envelope.WarningCodeProviderPartialDenial)
	}
	if !strings.Contains(env.Warnings[0].Message, "command") {
		t.Fatalf("Warnings[0].Message = %q, want it to name the denied action (command)", env.Warnings[0].Message)
	}
}

func TestParseEnvelope_DeniedActionsSurvivesIntoEnvelope(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "agy-denied-actions-1.2.7.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	d := newTestDriver(Config{})
	env, perr := d.parseEnvelope(fixture)
	if perr != nil {
		t.Fatalf("parseEnvelope: %v", perr)
	}
	if len(env.DeniedActions) != 1 {
		t.Fatalf("DeniedActions = %+v, want exactly 1 entry", env.DeniedActions)
	}
	if got := env.DeniedActions[0]; got.Action != "write_file" || got.DisplayName != "WriteToFile" {
		t.Fatalf("DeniedActions[0] = %+v, want {Action: write_file, DisplayName: WriteToFile}", got)
	}
}

func TestParseEnvelope_DeniedActionsSurvivesOnNonSuccessStatus(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "agy-denied-actions-canceled-synthetic.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	d := newTestDriver(Config{})
	env, perr := d.parseEnvelope(fixture)
	if perr != nil {
		t.Fatalf("parseEnvelope: %v", perr)
	}
	if env.Status != "CANCELED" {
		t.Fatalf("Status = %q, want %q", env.Status, "CANCELED")
	}
	if len(env.DeniedActions) != 1 {
		t.Fatalf("DeniedActions = %+v, want exactly 1 entry", env.DeniedActions)
	}
	if got := env.DeniedActions[0]; got.Action != "command" || got.DisplayName != "RunCommand" {
		t.Fatalf("DeniedActions[0] = %+v, want {Action: command, DisplayName: RunCommand}", got)
	}
}

func TestParseEnvelope_AbsentDeniedActionsIsUnchangedBehaviour(t *testing.T) {
	for _, name := range []string{"agy-refusal-1.1.22.json", "agy-benign-1.1.22.json"} {
		fixture, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatalf("read fixture %s: %v", name, err)
		}
		d := newTestDriver(Config{})
		env, perr := d.parseEnvelope(fixture)
		if perr != nil {
			t.Fatalf("parseEnvelope(%s): %v", name, perr)
		}
		if env.DeniedActions != nil {
			t.Fatalf("%s: DeniedActions = %+v, want nil (field absent from this fixture)", name, env.DeniedActions)
		}
	}
}
