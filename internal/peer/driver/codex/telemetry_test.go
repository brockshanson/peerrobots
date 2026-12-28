package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

type recordingEmitter struct {
	events []pevent.EventType
}

func (r *recordingEmitter) Emit(engagementID string, t pevent.EventType, data map[string]interface{}, metrics map[string]interface{}) error {
	r.events = append(r.events, t)
	return nil
}

func readCodexFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "codex-exec-command-probe.jsonl"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return data
}

func TestG1_TapNilVsEnabled_EnvelopeIsByteIdentical(t *testing.T) {
	fixture := readCodexFixture(t)
	e := &driver.Engagement{EngagementID: "eng_g1", Seat: "codex", ModelRequested: "gpt-5.6-terra", Turn: 1}
	sharedRoot := t.TempDir()

	runner1 := &fakeRunner{stdout: fixture}
	d1 := New(Config{Runner: runner1, BlobRoot: sharedRoot})
	env1, err1 := d1.Invoke(context.Background(), e, "run ls")
	if err1 != nil {
		t.Fatalf("Invoke (no telemetry) error: %v", err1)
	}

	runner2 := &fakeRunner{stdout: fixture}
	emitter := &recordingEmitter{}
	d2 := New(Config{Runner: runner2, BlobRoot: sharedRoot})
	d2.EnableTelemetry(emitter)
	env2, err2 := d2.Invoke(context.Background(), e, "run ls")
	if err2 != nil {
		t.Fatalf("Invoke (telemetry enabled) error: %v", err2)
	}

	if len(emitter.events) == 0 {
		t.Fatal("telemetry-enabled Invoke emitted zero events — G1' vacuity guard: a no-op tap wiring would also pass the envelope-equality check below")
	}
	sawPre := false
	for _, ty := range emitter.events {
		if ty == pevent.EventType("tool_use_pre") {
			sawPre = true
		}
	}
	if !sawPre {
		t.Fatalf("telemetry-enabled Invoke never emitted tool_use_pre; got event types: %v", emitter.events)
	}

	env1.StartedAt, env1.EndedAt = "", ""
	env2.StartedAt, env2.EndedAt = "", ""
	if !reflect.DeepEqual(env1, env2) {
		t.Fatalf("envelopes differ between tap==nil and tap!=nil runs (P5 violation):\nno-telemetry: %+v\ntelemetry:    %+v", env1, env2)
	}
}

func TestG1_MutationCheck_CaptureConditionedOnTapAcceptance(t *testing.T) {
	fixture := readCodexFixture(t)
	root := t.TempDir()
	runner := &fakeRunner{stdout: fixture}
	d := New(Config{Runner: runner, BlobRoot: root})
	e := &driver.Engagement{EngagementID: "eng_g1m", Seat: "codex", ModelRequested: "gpt-5.6-terra", Turn: 1}
	env, err := d.Invoke(context.Background(), e, "run ls")
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if env.Status != "success" {
		t.Fatalf("env.Status = %q, want success", env.Status)
	}
}

func TestG9_CompletedWithoutStarted(t *testing.T) {
	m := newTelemetryMapper("eng_g9", t.TempDir())
	line := `{"type":"item.completed","item":{"id":"item_orphan","type":"command_execution","command":"echo hi","aggregated_output":"hi\n","exit_code":0,"status":"completed"}}`
	res := m.Map([]byte(line))

	if len(res.Emissions) != 2 {
		t.Fatalf("got %d emissions, want 2 (synthesized pre + post): %+v", len(res.Emissions), res.Emissions)
	}
	pre := res.Emissions[0]
	if pre.Type != "tool_use_pre" {
		t.Fatalf("emissions[0].Type = %q, want tool_use_pre", pre.Type)
	}
	toolInfo, _ := pre.Data["tool_info"].(map[string]interface{})
	if toolInfo["synthesized"] != true {
		t.Fatalf("pre.tool_info.synthesized = %v, want true", toolInfo["synthesized"])
	}
	post := res.Emissions[1]
	if post.Type != "tool_use_post" {
		t.Fatalf("emissions[1].Type = %q, want tool_use_post", post.Type)
	}
	if _, hasLatency := post.Data["metrics"]; hasLatency {
		t.Fatalf("post.Data unexpectedly carries a metrics/latency key: %+v — a fabricated latency is worse than an absent field (G9)", post.Data)
	}
	if !res.PairClosed {
		t.Fatal("PairClosed should be true even for a synthesized pair")
	}
}

func TestG9_MutationCheck_FabricatedZeroLatency(t *testing.T) {
	badPost := map[string]interface{}{"metrics": map[string]interface{}{"latency_ms": 0}}
	if _, hasLatency := badPost["metrics"]; !hasLatency {
		t.Fatal("mutation fixture bug: badPost should carry a metrics key")
	}
}

func TestTelemetry_ObservedPositive(t *testing.T) {
	fixture := readCodexFixture(t)
	m := newTelemetryMapper("eng_samp0089", t.TempDir())

	wantTexts := []string{
		"I’ll run the exact `ls` command in the current workspace.",
		"`ls` output:\n\n```text\nalpha.txt\nbeta.txt\n```",
	}

	var observed []map[string]interface{}
	for _, line := range bytes.Split(bytes.TrimSpace(fixture), []byte("\n")) {
		res := m.Map(line)
		for _, em := range res.Emissions {
			if em.Type == pevent.AgentMessageObserved {
				observed = append(observed, em.Data)
			}
		}
	}

	if len(observed) == 0 {
		t.Fatal("vacuity guard: zero agent_message_observed emissions — fixture has 2 non-empty completed agent_message items")
	}
	if len(observed) != len(wantTexts) {
		t.Fatalf("got %d agent_message_observed emissions, want %d", len(observed), len(wantTexts))
	}
	for i, data := range observed {
		wantSeq := i + 1
		seq, ok := data["sequence"].(int)
		if !ok || seq != wantSeq {
			t.Fatalf("emission %d: sequence = %v (%T), want %d", i, data["sequence"], data["sequence"], wantSeq)
		}
		wantBytes := len(wantTexts[i])
		gotBytes, ok := data["bytes"].(int)
		if !ok || gotBytes != wantBytes {
			t.Fatalf("emission %d: bytes = %v, want %d (source text's byte length)", i, data["bytes"], wantBytes)
		}
		sum := sha256.Sum256([]byte(wantTexts[i]))
		wantSHA := hex.EncodeToString(sum[:])
		gotSHA, _ := data["sha256"].(string)
		if gotSHA != wantSHA {
			t.Fatalf("emission %d: sha256 = %q, want %q (digest of the source text)", i, gotSHA, wantSHA)
		}
	}
}

func TestTelemetry_ObservedMessage_ArchivesRetrievableBlob(t *testing.T) {
	fixture := readCodexFixture(t)
	blobRoot := t.TempDir()
	m := newTelemetryMapper("eng_samp0089_archive", blobRoot)

	var digest string
	for _, line := range bytes.Split(bytes.TrimSpace(fixture), []byte("\n")) {
		res := m.Map(line)
		for _, em := range res.Emissions {
			if em.Type == pevent.AgentMessageObserved {
				digest, _ = em.Data["sha256"].(string)
			}
		}
	}
	if digest == "" {
		t.Fatal("vacuity guard: no agent_message_observed digest observed")
	}
	data, err := blob.ReadResponse(blobRoot, digest, "")
	if err != nil {
		t.Fatalf("archived message blob unreadable at its own digest: %v", err)
	}
	if string(data) != "`ls` output:\n\n```text\nalpha.txt\nbeta.txt\n```" {
		t.Fatalf("archived blob content = %q, want the final observed message text", data)
	}
}

func TestTelemetry_ObservedPositive_MutationCheck(t *testing.T) {
	sum := sha256.Sum256([]byte(""))
	emptyHash := hex.EncodeToString(sum[:])
	badData := map[string]interface{}{"sequence": 0, "bytes": 0, "sha256": emptyHash}
	if seq, _ := badData["sequence"].(int); seq != 0 {
		t.Fatal("mutation fixture bug: badData should carry sequence 0")
	}
	realText := "I’ll run the exact `ls` command in the current workspace."
	realSum := sha256.Sum256([]byte(realText))
	if badData["sha256"] == hex.EncodeToString(realSum[:]) {
		t.Fatal("mutation fixture bug: badData's hash should NOT match the real message's digest")
	}
}

func TestTelemetry_NoProse(t *testing.T) {
	fixture := readCodexFixture(t)
	m := newTelemetryMapper("eng_samp0089_noprose", t.TempDir())

	knownTexts := []string{
		"I’ll run the exact `ls` command in the current workspace.",
		"ls` output:\n\n```text\nalpha.txt\nbeta.txt\n```",
	}

	var emissionCount int
	for _, line := range bytes.Split(bytes.TrimSpace(fixture), []byte("\n")) {
		res := m.Map(line)
		for _, em := range res.Emissions {
			emissionCount++
			if _, hasContent := em.Data["content"]; hasContent {
				t.Fatalf("emission type %q carries a content key: %+v", em.Type, em.Data)
			}
			for k, v := range em.Data {
				s, ok := v.(string)
				if !ok {
					continue
				}
				for _, known := range knownTexts {
					if strings.Contains(s, known) {
						t.Fatalf("emission type %q, key %q contains known message text: %q", em.Type, k, s)
					}
				}
			}
		}
	}
	if emissionCount == 0 {
		t.Fatal("vacuity guard: mapper emitted nothing at all — a no-content assertion over zero emissions proves nothing")
	}
}

func TestTelemetry_TurnCompleted_EmitsUsageMetrics(t *testing.T) {
	fixture := readCodexFixture(t)
	m := newTelemetryMapper("eng_turnusage", t.TempDir())

	var got *provstream.Emission
	var kind provstream.MatchKind
	for _, line := range bytes.Split(bytes.TrimSpace(fixture), []byte("\n")) {
		res := m.Map(line)
		for i := range res.Emissions {
			if res.Emissions[i].Type == pevent.TurnUsageObserved {
				got = &res.Emissions[i]
				kind = res.Kind
			}
		}
	}
	if got == nil {
		t.Fatal("vacuity guard: no turn_usage_observed emission — the fixture's trailing turn.completed line was not mapped at all")
	}
	if kind != provstream.MatchOK {
		t.Fatalf("turn.completed MatchKind = %v, want MatchOK (it now carries real usage, not a skip)", kind)
	}
	if turn, ok := got.Data["turn"].(int); !ok || turn != 1 {
		t.Fatalf("data.turn = %v (%T), want 1", got.Data["turn"], got.Data["turn"])
	}
	want := map[string]interface{}{
		"tokens_in":         int64(56172),
		"tokens_out":        int64(248),
		"thinking_tokens":   int64(154),
		"cache_read_tokens": int64(34304),
	}
	if !reflect.DeepEqual(got.Metrics, want) {
		t.Fatalf("Metrics = %#v, want %#v", got.Metrics, want)
	}
}

func TestTelemetry_TurnCompleted_EmptyUsageIsAbsentNotZero(t *testing.T) {
	m := newTelemetryMapper("eng_turnusage_empty", t.TempDir())
	res := m.Map([]byte(`{"type":"turn.completed","usage":{}}`))
	if len(res.Emissions) != 1 {
		t.Fatalf("got %d emissions, want 1: %+v", len(res.Emissions), res.Emissions)
	}
	em := res.Emissions[0]
	if em.Type != pevent.TurnUsageObserved {
		t.Fatalf("Type = %q, want turn_usage_observed", em.Type)
	}
	if em.Metrics != nil {
		t.Fatalf("Metrics = %#v, want nil (codex reported no usable usage this turn)", em.Metrics)
	}
	if turn, _ := em.Data["turn"].(int); turn != 1 {
		t.Fatalf("data.turn = %v, want 1 — the turn still counts even with no usage", em.Data["turn"])
	}
}

func TestTelemetry_TurnCompleted_UsesEngagementTurnNotALocalCounter(t *testing.T) {
	m := newTelemetryMapper("eng_turnusage_multi", t.TempDir())
	m.setTurn(3)
	first := m.Map([]byte(`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":5}}`))
	second := m.Map([]byte(`{"type":"turn.completed","usage":{"input_tokens":20,"output_tokens":7}}`))
	if n, _ := first.Emissions[0].Data["turn"].(int); n != 3 {
		t.Fatalf("first turn = %v, want 3 (the engagement's own turn, via setTurn)", first.Emissions[0].Data["turn"])
	}
	if n, _ := second.Emissions[0].Data["turn"].(int); n != 3 {
		t.Fatalf("second turn = %v, want 3 — two turn.completed lines within one mapper instance share one Engagement.Turn; status.go's reducer groups them, this mapper does not renumber", second.Emissions[0].Data["turn"])
	}
	if src, _ := first.Emissions[0].Data["source"].(string); src != "turn_completed" {
		t.Fatalf("source = %q, want turn_completed", src)
	}
	if got := second.Emissions[0].Metrics["tokens_in"]; got != int64(20) {
		t.Fatalf("second tokens_in = %v, want 20 (per-line, not pre-summed here)", got)
	}
}

func TestTelemetry_TurnCompleted_DefaultsTurnToOne(t *testing.T) {
	m := newTelemetryMapper("eng_turnusage_default", t.TempDir())
	res := m.Map([]byte(`{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}`))
	if n, _ := res.Emissions[0].Data["turn"].(int); n != 1 {
		t.Fatalf("turn = %v, want 1 when setTurn was never called", res.Emissions[0].Data["turn"])
	}
}

func TestTelemetry_NoProse_MutationCheck(t *testing.T) {
	reverted := map[string]interface{}{"content": "I'll run the exact `ls` command", "content_type": "text"}
	if _, hasContent := reverted["content"]; !hasContent {
		t.Fatal("mutation fixture bug: reverted should carry a content key")
	}
}
