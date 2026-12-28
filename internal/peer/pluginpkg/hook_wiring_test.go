package pluginpkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEveryPayloadScriptIsWiredToAHook(t *testing.T) {
	payload := repoPayloadDir(t)

	raw, err := os.ReadFile(filepath.Join(payload, "hooks.json"))
	if err != nil {
		t.Fatalf("read payload hooks.json: %v", err)
	}
	commands := string(raw)

	entries, err := os.ReadDir(filepath.Join(payload, "scripts"))
	if err != nil {
		t.Fatalf("read payload scripts dir: %v", err)
	}

	var scripts []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		scripts = append(scripts, e.Name())
	}
	if len(scripts) == 0 {
		t.Fatal("payload ships no scripts at all — this test would pass vacuously")
	}

	for _, name := range scripts {
		if !strings.Contains(commands, "scripts/"+name) {
			t.Errorf("payload ships scripts/%s but no hook entry names it — it will be embedded, emitted, and never run", name)
		}
	}

	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("payload hooks.json is not the expected shape: %v", err)
	}
	named := 0
	for event, groups := range doc.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				rel := strings.TrimPrefix(h.Command, PlaceholderPluginRoot+"/")
				if rel == h.Command {
					t.Errorf("%s hook command %q is not rooted at the plugin-root placeholder", event, h.Command)
					continue
				}
				named++
				if _, err := os.Stat(filepath.Join(payload, filepath.FromSlash(rel))); err != nil {
					t.Errorf("%s hook names %q, which is not in the payload: %v", event, rel, err)
				}
			}
		}
	}
	if named == 0 {
		t.Fatal("hooks.json names no commands — the reverse check would pass vacuously")
	}
}
