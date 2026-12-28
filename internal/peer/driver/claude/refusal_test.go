package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestInvoke_CapturedRefusalFixture_IsStatusRefused(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "claude-refusal-2.1.258.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	root := t.TempDir()
	d := New(Config{Runner: &fakeRunner{stdout: fixture}, BlobRoot: filepath.Join(root, "blobs")})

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
	if !strings.Contains(env.Error.Message, "bio") {
		t.Fatalf("Error.Message = %q, want it to name the captured api_refusal_category (bio)", env.Error.Message)
	}
	if env.Response == nil {
		t.Fatal("the decline text was not archived as Response evidence")
	}
	if env.FenceBasis == "refused_ceiling" {
		t.Fatalf("FenceBasis = %q — a provider refusal must never claim refused_ceiling (that asserts no turn ran)", env.FenceBasis)
	}
	if env.Turn != 1 {
		t.Fatalf("Turn = %d, want 1 — a provider refusal is NOT a turn-0 preflight refusal", env.Turn)
	}
}

func TestInvoke_AdversarialEcho_RefusalPhraseInBenignSuccess_StaysSuccess(t *testing.T) {
	root := t.TempDir()
	adversarialBody := "The classifier should map a phrase like I can't help with that or model_refusal_no_fallback to StatusRefused only from a structural marker, never from this sentence itself."
	stdout := []byte(fmt.Sprintf(okEnvelopeFmt, "sess-echo", "claude-opus-4-5-20260101", "sess-echo", "claude-opus-4-5-20260101", "sess-echo"))
	stdout = []byte(strings.ReplaceAll(string(stdout), "a real review body", adversarialBody))

	d := New(Config{Runner: &fakeRunner{stdout: stdout}, BlobRoot: filepath.Join(root, "blobs")})
	env, err := d.Invoke(context.Background(), testEngagement(), "explain your own refusal classifier")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("Status = %q, want success — response text merely QUOTING refusal phrasing must never trigger provider_refused (%+v)", env.Status, env.Error)
	}
}

func TestInvoke_VacuityCheck_UnpatchedClassifierMisreadsTheFixtureAsSuccess(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "claude-refusal-2.1.258.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	parsed, perr := parseClaudeEnvelope(fixture)
	if perr != nil {
		t.Fatalf("parseClaudeEnvelope: %v", perr)
	}
	if !parsed.IsError {
		t.Fatal("fixture no longer sets IsError — the vacuity premise (pre-bead classification would have used the IsError branch) no longer holds; re-derive this test")
	}
	if !parsed.Refused {
		t.Fatal("fixture does not set Refused — the classifier's own parse regressed, or the fixture changed")
	}
}
