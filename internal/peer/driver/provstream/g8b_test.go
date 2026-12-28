package provstream

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func TestG8b_SchemaBranchesExistForEveryEmittableType(t *testing.T) {
	schemaPath := findSchemaFile(t)
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	schema := string(data)

	emittable := []string{
		string(pevent.ToolUsePre),
		string(pevent.ToolUsePost),
		string(pevent.AgentMessageObserved),
		string(pevent.TelemetrySilent),
		string(pevent.TurnUsageObserved),
	}
	for _, ty := range emittable {
		needle := `"const": "` + ty + `"`
		if !strings.Contains(schema, needle) {
			t.Fatalf("schemas/event.v2.json has no allOf branch for event_type %q (looked for %s) — this lane must not emit an unbranched type (D-7b)", ty, needle)
		}
	}
}

func TestG8b_NoRawEventTypeCast(t *testing.T) {
	root := repoRoot(t)
	rawCast := regexp.MustCompile(`pevent\.EventType\(`)

	dirs := []string{
		filepath.Join(root, "internal/peer/driver/codex"),
		filepath.Join(root, "internal/peer/driver/gemini"),
		filepath.Join(root, "internal/peer/driver/provstream"),
		filepath.Join(root, "internal/peer/askseat"),
		filepath.Join(root, "internal/peer/engage"),
	}
	exempt := map[string]bool{}

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || exempt[entry.Name()] {
				continue
			}
			if strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			if rawCast.Match(data) {
				t.Fatalf("%s contains a raw pevent.EventType(...) cast — emit through a Lane-A-shipped const instead (D-7b)", path)
			}
		}
	}
}

func findSchemaFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "schemas", "event.v2.json")
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find repo root (no go.mod found walking up)")
		}
		dir = parent
	}
}
