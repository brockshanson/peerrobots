package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefusalFixture_RedactionIsNarrowAndPinned(t *testing.T) {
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
	if env.Status != "refused" {
		t.Fatalf("Status = %q, want refused — the redaction must not disturb classification", env.Status)
	}
	if env.Error == nil || !strings.Contains(env.Error.Message, "bio") {
		t.Fatalf("Error = %+v, want it to still name the captured api_refusal_category (bio)", env.Error)
	}

	realHomePrefix := "/Users/" + "fixture-account"
	if strings.Contains(string(fixture), realHomePrefix) {
		t.Fatal("fixture still contains the real capturing-host home path — redaction reverted")
	}
	dashMangledHome := "-Users-" + "fixture-account"
	if strings.Contains(string(fixture), dashMangledHome) {
		t.Fatal("fixture still contains the dash-mangled capturing-host home path — redaction reverted")
	}

	var parsed []map[string]json.RawMessage
	if err := json.Unmarshal(fixture, &parsed); err != nil {
		t.Fatalf("unmarshal fixture as array of records: %v", err)
	}
	var sawPluginPath, sawMemoryAuto, sawCwd bool
	for _, rec := range parsed {
		if raw, ok := rec["plugins"]; ok {
			var plugins []map[string]any
			if err := json.Unmarshal(raw, &plugins); err != nil {
				t.Fatalf("unmarshal plugins: %v", err)
			}
			for _, p := range plugins {
				path, _ := p["path"].(string)
				if path == "" {
					continue
				}
				sawPluginPath = true
				if path != "/Users/agent/.claude/plugins/cache/openai-codex/codex/1.0.4" {
					t.Fatalf("plugins[].path redacted value drifted: got %q", path)
				}
			}
		}
		if raw, ok := rec["memory_paths"]; ok {
			var mp map[string]string
			if err := json.Unmarshal(raw, &mp); err != nil {
				t.Fatalf("unmarshal memory_paths: %v", err)
			}
			if auto, ok := mp["auto"]; ok {
				sawMemoryAuto = true
				const wantAuto = "/Users/agent/.claude/projects/fixture-workspace/memory/"
				if auto != wantAuto {
					t.Fatalf("memory_paths.auto redacted value drifted: got %q, want %q", auto, wantAuto)
				}
			}
		}
		if raw, ok := rec["cwd"]; ok {
			var cwd string
			if err := json.Unmarshal(raw, &cwd); err != nil {
				t.Fatalf("unmarshal cwd: %v", err)
			}
			if cwd != "" {
				sawCwd = true
				const wantCwd = "/tmp/peer-fixture/captures"
				if cwd != wantCwd {
					t.Fatalf("cwd redacted value drifted: got %q, want %q", cwd, wantCwd)
				}
			}
		}
	}
	if !sawPluginPath {
		t.Fatal("expected to find a plugins[].path field in the fixture — has the fixture shape changed?")
	}
	if !sawMemoryAuto {
		t.Fatal("expected to find a memory_paths.auto field in the fixture — has the fixture shape changed?")
	}
	if !sawCwd {
		t.Fatal("expected to find a cwd field in the fixture — has the fixture shape changed?")
	}

}

func TestStreamFixture_RedactionIsNarrowAndPinned(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "claude-stream-2.1.283.ndjson"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	realHomePrefix := "/Users/" + "fixture-account"
	if strings.Contains(string(fixture), realHomePrefix) {
		t.Fatal("fixture still contains the real capturing-host home path — redaction reverted")
	}

	var first map[string]json.RawMessage
	firstLine := strings.SplitN(string(fixture), "\n", 2)[0]
	if err := json.Unmarshal([]byte(firstLine), &first); err != nil {
		t.Fatalf("unmarshal first line: %v", err)
	}
	var cwd string
	if raw, ok := first["cwd"]; ok {
		if err := json.Unmarshal(raw, &cwd); err != nil {
			t.Fatalf("unmarshal cwd: %v", err)
		}
	}
	const wantCwd = "/REDACTED/claude-fixture-capture-dir"
	if cwd != wantCwd {
		t.Fatalf("cwd redacted value drifted: got %q, want %q", cwd, wantCwd)
	}

	var tools []string
	if raw, ok := first["tools"]; ok {
		_ = json.Unmarshal(raw, &tools)
	}
	if !rosterMatches(tools, expectedRosterTools) {
		t.Fatalf("fixture's tools = %v, want %v — has the fixture been hand-edited beyond the cwd redaction?", tools, expectedRosterTools)
	}
}
