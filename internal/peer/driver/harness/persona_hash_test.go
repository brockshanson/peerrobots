package harness

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func mintPersonaEvent(t *testing.T, opts MintOptions, agentType string) pevent.Event {
	t.Helper()
	opts.HomeAgentsDir = DisableHomeAgentsDir
	opts.Payload = PreToolUsePayload{SessionID: "persona-fixture", ToolName: "Agent", ToolUseID: "persona-tool"}
	opts.Payload.ToolInput.SubagentType = agentType
	opts.Payload.ToolInput.Prompt = "inspect the fixture"
	result, err := MintOnPreToolUse(opts)
	if err != nil || !result.Allowed {
		t.Fatalf("mint failed: result=%+v err=%v", result, err)
	}
	f, err := os.Open(filepath.Join(opts.LogDir, pevent.StreamFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	for decoder.More() {
		var event pevent.Event
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event.EngagementID == result.EngagementID && event.EventType == string(pevent.EngagementStarted) {
			return event
		}
	}
	t.Fatal("mint did not append its engagement_started event")
	return pevent.Event{}
}

func TestMintPersonaHashTracksDefinitionBytes(t *testing.T) {
	opts := testRoots(t)
	if err := os.MkdirAll(opts.AgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(opts.AgentsDir, "persona-worker.md")
	var previous string
	for _, body := range []string{"Inspect the widget.\n", "Inspect the revised widget.\n"} {
		content := []byte("---\nname: persona-worker\ntools: Read, Grep, Glob\n---\n" + body)
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		event := mintPersonaEvent(t, opts, "persona-worker")
		sum := sha256.Sum256(content)
		want := fmt.Sprintf("p_%x", sum[:8])
		if event.PersonaHash != want {
			t.Fatalf("stored persona_hash=%q; want definition content hash %q", event.PersonaHash, want)
		}
		if previous != "" && previous == event.PersonaHash {
			t.Fatal("body-only edit did not change stored persona_hash")
		}
		previous = event.PersonaHash
	}
}

func TestMintPersonaHashFallbackWithoutDefinitionFile(t *testing.T) {
	for _, agentType := range []string{"Explore", "unknown-persona-fixture"} {
		t.Run(agentType, func(t *testing.T) {
			event := mintPersonaEvent(t, testRoots(t), agentType)
			if !strings.HasPrefix(event.PersonaHash, "p_") || len(event.PersonaHash) != 18 {
				t.Fatalf("missing schema-compatible label fallback: %q", event.PersonaHash)
			}
		})
	}
}

func TestDefinitionPersonaHashUsesParsedSnapshot(t *testing.T) {
	dir := t.TempDir()
	content := []byte("---\nname: snapshot-worker\ntools: Read\n---\nOriginal body.\n")
	path := filepath.Join(dir, "snapshot-worker.md")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	def, _, err := ResolveAgentDefinition("snapshot-worker", ResolveOptions{ProjectAgentsDir: dir, HomeAgentsDir: DisableHomeAgentsDir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed after resolution"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	if def.PersonaHash != fmt.Sprintf("p_%x", sum[:8]) {
		t.Fatalf("fingerprint does not identify the parsed bytes: %q", def.PersonaHash)
	}
}
