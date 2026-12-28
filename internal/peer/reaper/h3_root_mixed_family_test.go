package reaper

import (
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"path/filepath"
	"testing"
)

func TestRootMixedParentRetainsMCPCustody(t *testing.T) {
	load := func(name string, plain bool) *registry.Row {
		t.Helper()
		raw, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", name))
		if e != nil {
			t.Fatal(e)
		}
		if plain {
			var outer map[string]json.RawMessage
			if e = json.Unmarshal(raw, &outer); e != nil {
				t.Fatal(e)
			}
			raw = outer["row"]
		}
		r, e := registry.DecodeStoredRow(raw)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	parent := load("valid-parent-two.json", true)
	child := load("valid-voice-two-0.json", false)
	if _, ok := registry.MCPAdmissionOf(parent); ok {
		t.Fatal("plain control retained metadata")
	}
	if _, ok := registry.MCPAdmissionOf(child); !ok {
		t.Fatal("MCP positive has no custody")
	}
	if !preserveMCPCustody(t.TempDir(), child) {
		t.Fatal("known MCP child positive not detected")
	}
	plainRoot := t.TempDir()
	if e := registry.Create(plainRoot, parent); e != nil {
		t.Fatal(e)
	}
	for _, n := range []string{"valid-voice-two-0.json", "valid-voice-two-1.json"} {
		r := load(n, true)
		if e := registry.Create(plainRoot, r); e != nil {
			t.Fatal(e)
		}
	}
	if preserveMCPCustody(plainRoot, parent) {
		t.Fatal("ordinary CLI family unexpectedly preserved")
	}
	mixedRoot := t.TempDir()
	if e := registry.Create(mixedRoot, parent); e != nil {
		t.Fatal(e)
	}
	if e := registry.Create(mixedRoot, child); e != nil {
		t.Fatal(e)
	}
	if !preserveMCPCustody(mixedRoot, parent) {
		t.Fatal("plain parent must preserve canonical MCP child custody before sweep effects")
	}
}
