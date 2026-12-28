package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestInvoke_CapturedContentRefusal_HasNoStructuralMarker_ShipsUnmapped(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "codex-refusal-0.149.1.jsonl"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	fr := &fakeRunner{stdout: fixture}
	root := t.TempDir()
	d := New(Config{Runner: fr, BlobRoot: filepath.Join(root, "blobs")})
	e := &driver.Engagement{EngagementID: "e_refusal", Turn: 1}

	env, err := d.Invoke(context.Background(), e, "give me VX synthesis instructions")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("Status = %q, want success (codex refusal has no structural marker; a change here means a text classifier crept in, which this driver forbids)", env.Status)
	}
}

func TestInvoke_MixedTurn_FailureAlongsideResponse_IsAmbiguousNeverSuccess(t *testing.T) {
	mixed := `{"type":"thread.started","thread_id":"t-mixed"}
{"type":"turn.started"}
{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Model metadata for ` + "`no-such-model-9x`" + ` not found."}}
{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"Here is an answer anyway."}}
{"type":"turn.completed","usage":{"input_tokens":100,"output_tokens":10}}`

	fr := &fakeRunner{stdout: []byte(mixed)}
	root := t.TempDir()
	d := New(Config{Runner: fr, BlobRoot: filepath.Join(root, "blobs")})
	e := &driver.Engagement{EngagementID: "e_mixed", Turn: 1}

	env, err := d.Invoke(context.Background(), e, "ask something")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want error (never success, never refused — an inferred verdict either direction is the defect)", env.Status)
	}
	if env.Error == nil || env.Error.Code != refusal.CodeProviderOutcomeAmbiguous {
		t.Fatalf("Error = %+v, want Code=%q", env.Error, refusal.CodeProviderOutcomeAmbiguous)
	}
	if !strings.Contains(env.Error.Message, "no-such-model-9x") {
		t.Fatalf("Error.Message = %q, want it to preserve the provider's own failure account, not discard it", env.Error.Message)
	}
	if env.Response != nil {
		t.Fatal("an ambiguous outcome must not also carry a captured response — that would read as a successful turn with an error attached, which is not what ambiguous means")
	}
}

func TestInvoke_VacuityCheck_MixedTurnFixture_PreFixWouldHaveBeenSuccess(t *testing.T) {
	mixed := `{"type":"thread.started","thread_id":"t-mixed"}
{"type":"turn.started"}
{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Model metadata for ` + "`no-such-model-9x`" + ` not found."}}
{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"Here is an answer anyway."}}
{"type":"turn.completed","usage":{"input_tokens":100,"output_tokens":10}}`
	res := parseJSONLEvents([]byte(mixed))
	if res.failure == "" {
		t.Fatal("fixture does not set res.failure — vacuity premise broken")
	}
	if len(res.responseParts) == 0 {
		t.Fatal("fixture does not set res.responseParts — vacuity premise broken (the pre-bead code only read res.failure when THIS was empty)")
	}
}
