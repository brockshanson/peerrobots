package codex

import (
	"context"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestInvoke_EffortRequestedOverridesConfigDefault(t *testing.T) {
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir(), ReasoningEffort: "xhigh"})
	e := &driver.Engagement{EngagementID: "effort-argv-invoke", Turn: 1, ModelRequested: "gpt-5.6-terra", EffortRequested: "medium"}

	if _, err := d.Invoke(context.Background(), e, "effort override probe"); err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}

	if !argvHasPair(fr.gotArgs, "-c", `model_reasoning_effort="medium"`) {
		t.Fatalf("argv did not carry the per-call effort override; got: %#v", fr.gotArgs)
	}
	if argvHasPair(fr.gotArgs, "-c", `model_reasoning_effort="xhigh"`) {
		t.Fatalf("argv carried the Config default instead of the per-call override; got: %#v", fr.gotArgs)
	}
}

func TestInvoke_EffortRequestedEmptyFallsBackToConfigDefault(t *testing.T) {
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir(), ReasoningEffort: "low"})
	e := &driver.Engagement{EngagementID: "effort-argv-fallback", Turn: 1, ModelRequested: "gpt-5.6-terra"}

	if _, err := d.Invoke(context.Background(), e, "effort fallback probe"); err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}

	if !argvHasPair(fr.gotArgs, "-c", `model_reasoning_effort="low"`) {
		t.Fatalf("argv did not fall back to the Config default; got: %#v", fr.gotArgs)
	}
}

func TestResume_EffortRequestedOverridesConfigDefault(t *testing.T) {
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir(), ReasoningEffort: "xhigh"})
	threadID := "thread-effort-resume"
	e := &driver.Engagement{
		EngagementID: "effort-argv-resume", Turn: 2, ModelRequested: "gpt-5.6-terra", EffortRequested: "high",
		Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
	}

	if _, err := d.Resume(context.Background(), e, "effort override resume probe"); err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}

	if !argvHasPair(fr.gotArgs, "-c", `model_reasoning_effort="high"`) {
		t.Fatalf("resume argv did not carry the per-call effort override; got: %#v", fr.gotArgs)
	}
}

func argvHasPair(argv []string, flag, value string) bool {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag && argv[i+1] == value {
			return true
		}
	}
	return false
}
