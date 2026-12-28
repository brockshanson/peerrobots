package codex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveObservedModelUsesLastTurnContext(t *testing.T) {
	codexHome := t.TempDir()
	threadID := "two-turn-thread"
	rolloutDir := filepath.Join(codexHome, "sessions", "2026", "11", "06")
	if err := os.MkdirAll(rolloutDir, 0700); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(rolloutDir, "rollout-2026-11-06T00-00-00-"+threadID+".jsonl")
	contents := `{"type":"turn_context","payload":{"model":"first-turn-model"}}
{"type":"item.completed","item":{"type":"agent_message","text":"first turn"}}
{"type":"turn_context","payload":{"model":"resumed-turn-model"}}
`
	if err := os.WriteFile(rollout, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}

	if got := ResolveObservedModel(codexHome, threadID); got != "resumed-turn-model" {
		t.Fatalf("ResolveObservedModel = %q, want last turn_context model %q", got, "resumed-turn-model")
	}
}
