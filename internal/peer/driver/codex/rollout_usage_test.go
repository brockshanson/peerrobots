package codex

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestLatestRolloutTokenUsage_RealFixture(t *testing.T) {
	snap, ok := latestRolloutTokenUsage(filepath.Join("testdata", "rollout-token-count-sample.jsonl"))
	if !ok {
		t.Fatal("vacuity guard: no token_count line found in the recorded fixture")
	}
	if snap.InputTokens != 14699785 || snap.OutputTokens != 42843 || snap.CachedInputTokens != 14548096 || snap.ReasoningOutputTokens != 14169 {
		t.Fatalf("latest snapshot = %+v, want the fixture's LAST line's totals (the latest, not the first or an average)", snap)
	}
	if snap.UsedPercent == nil || *snap.UsedPercent != 1.0 {
		t.Fatalf("UsedPercent = %v, want 1.0 from rate_limits.primary", snap.UsedPercent)
	}
}

func TestLatestRolloutTokenUsage_MalformedShapeIsAbsentNotWrong(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl")
	body := `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"output_tokens":5}}}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := latestRolloutTokenUsage(path); ok {
		t.Fatal("a token_count line missing input_tokens must not be treated as a usable reading")
	}
}

type recordingUsageEmitter struct {
	calls []struct {
		data    map[string]interface{}
		metrics map[string]interface{}
	}
}

func (r *recordingUsageEmitter) Emit(_ string, t pevent.EventType, data, metrics map[string]interface{}) error {
	if t != pevent.TurnUsageObserved {
		return nil
	}
	r.calls = append(r.calls, struct {
		data    map[string]interface{}
		metrics map[string]interface{}
	}{data, metrics})
	return nil
}

func writeRollout(t *testing.T, codexHome, threadID string, body string) {
	t.Helper()
	dir := filepath.Join(codexHome, "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-2026-12-11T00-00-00-"+threadID+".jsonl")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func tokenCountLine(input, cached, output, reasoning int64, usedPercent float64) string {
	return `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{` +
		`"input_tokens":` + itoa(input) + `,"cached_input_tokens":` + itoa(cached) +
		`,"output_tokens":` + itoa(output) + `,"reasoning_output_tokens":` + itoa(reasoning) +
		`}},"rate_limits":{"primary":{"used_percent":` + ftoa(usedPercent) + `,"window_minutes":10080,"resets_at":1797629572}}}}` + "\n"
}

func itoa(n int64) string   { return strconv.FormatInt(n, 10) }
func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) }

func TestRolloutUsagePoll_EmitsDeltaAndStops(t *testing.T) {
	codexHome := t.TempDir()
	threadID := "01a2670f-aaaa-7461-b160-a23b1ca6a78e"
	writeRollout(t, codexHome, threadID, tokenCountLine(100, 0, 10, 0, 0))

	emitter := &recordingUsageEmitter{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	threadIDFn := func() string { return threadID }
	stop := startRolloutUsagePoll(ctx, emitter, codexHome, "eng_poll_test", 1, "", 15*time.Millisecond, threadIDFn)

	time.Sleep(60 * time.Millisecond)
	writeRollout(t, codexHome, threadID, tokenCountLine(100, 0, 10, 0, 0)+tokenCountLine(250, 50, 30, 5, 0.5))
	time.Sleep(60 * time.Millisecond)
	stop()

	if len(emitter.calls) == 0 {
		t.Fatal("vacuity guard: the poller emitted nothing within 120ms at a 15ms interval")
	}
	last := emitter.calls[len(emitter.calls)-1]
	if last.data["source"] != "rollout" {
		t.Fatalf("data.source = %v, want rollout", last.data["source"])
	}
	if last.data["turn"] != 1 {
		t.Fatalf("data.turn = %v, want 1", last.data["turn"])
	}
	if last.metrics["tokens_in"] != int64(250) {
		t.Fatalf("tokens_in = %v, want 250 (fresh thread, baseline 0, no resume to subtract)", last.metrics["tokens_in"])
	}
	quota, _ := last.data["quota"].(map[string]interface{})
	if quota == nil || quota["used_percent"] != 0.5 {
		t.Fatalf("quota = %+v, want used_percent 0.5", quota)
	}
}

func TestRolloutUsagePoll_ResumeSubtractsStartingBaseline(t *testing.T) {
	codexHome := t.TempDir()
	threadID := "01a2670f-bbbb-7461-b160-a23b1ca6a78e"
	writeRollout(t, codexHome, threadID, tokenCountLine(1000, 0, 100, 0, 0))

	emitter := &recordingUsageEmitter{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stop := startRolloutUsagePoll(ctx, emitter, codexHome, "eng_resume_test", 2, threadID, 15*time.Millisecond, func() string { return threadID })
	time.Sleep(30 * time.Millisecond)
	writeRollout(t, codexHome, threadID, tokenCountLine(1000, 0, 100, 0, 0)+tokenCountLine(1400, 0, 180, 0, 0))
	time.Sleep(60 * time.Millisecond)
	stop()

	if len(emitter.calls) == 0 {
		t.Fatal("vacuity guard: no emissions from the resume poller")
	}
	last := emitter.calls[len(emitter.calls)-1]
	if last.metrics["tokens_in"] != int64(400) {
		t.Fatalf("tokens_in = %v, want 400 (1400 - the 1000-token starting baseline), not the thread's lifetime total", last.metrics["tokens_in"])
	}
	if last.data["turn"] != 2 {
		t.Fatalf("data.turn = %v, want 2 (the caller's own engagement turn)", last.data["turn"])
	}
}

func TestRolloutUsagePoll_ZeroIntervalDisablesPolling(t *testing.T) {
	emitter := &recordingUsageEmitter{}
	stop := startRolloutUsagePoll(context.Background(), emitter, t.TempDir(), "eng_disabled", 1, "", 0, func() string { return "x" })
	stop()
	if len(emitter.calls) != 0 {
		t.Fatalf("expected zero emissions with interval=0, got %d", len(emitter.calls))
	}
}

func TestResolveRolloutUsagePollInterval(t *testing.T) {
	if got := ResolveRolloutUsagePollInterval(nil); got != DefaultRolloutUsagePollInterval {
		t.Fatalf("nil getenv = %v, want default", got)
	}
	getenv := func(k string) string {
		if k == "PEER_CODEX_USAGE_POLL_INTERVAL" {
			return "5s"
		}
		return ""
	}
	if got := ResolveRolloutUsagePollInterval(getenv); got != 5*time.Second {
		t.Fatalf("got %v, want 5s", got)
	}
	zero := func(string) string { return "0" }
	if got := ResolveRolloutUsagePollInterval(zero); got != 0 {
		t.Fatalf("\"0\" should disable polling, got %v", got)
	}
	bad := func(string) string { return "not-a-duration" }
	if got := ResolveRolloutUsagePollInterval(bad); got != DefaultRolloutUsagePollInterval {
		t.Fatalf("unparseable value should fall back to default, got %v", got)
	}
}
