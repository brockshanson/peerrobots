package mcpinstall

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCompactJSONManualBoundaryNeverReadsOrWrites(t *testing.T) {
	for _, shape := range []string{`{}`, `{"project":{}}`, "{\n  \"project\": {}\n}\n"} {
		for _, newline := range []string{"", "\n"} {
			for _, dry := range []bool{false, true} {
				root := t.TempDir()
				path := filepath.Join(root, "servers.json")
				command := fixtureAbsolutePeerCommand("bin", "peer")
				before := []byte(shape + newline)
				if !json.Valid(before) {
					t.Fatalf("invalid fixture: %q", before)
				}
				if err := os.WriteFile(path, before, 0600); err != nil {
					t.Fatal(err)
				}
				info, _ := os.Stat(path)
				r, err := Install(Options{PeerCommand: command, DryRun: dry, Getenv: func(string) string { t.Fatal("manual path inspected private environment"); return path }, HomeDir: func() (string, error) { t.Fatal("manual path inspected home"); return root, nil }})
				if err != nil {
					t.Fatal(err)
				}
				after, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				later, _ := os.Stat(path)
				if !bytes.Equal(before, after) || info.Mode() != later.Mode() || !info.ModTime().Equal(later.ModTime()) {
					t.Fatal("private compact JSON changed")
				}
				if r.Outcome != OutcomeNoConfig || r.ConfigPath != "" || !strings.Contains(r.Message, "Nothing was changed.") || !strings.Contains(r.PreviewJSON, `"command": `+strconv.Quote(command)) {
					t.Fatalf("manual boundary claimed installation: %+v", r)
				}
				t.Logf("shape=%q dry=%v outcome=%s bytes=%d unchanged=true", string(before), dry, r.Outcome, len(after))
			}
		}
	}
}

func TestManualSnippetRequiresAbsoluteCommand(t *testing.T) {
	for _, command := range []string{"", "peer", "relative/peer"} {
		r, err := Install(Options{PeerCommand: command})
		if err != nil {
			t.Fatal(err)
		}
		if r.PreviewJSON != "" || r.Outcome != OutcomeNoConfig || !strings.Contains(r.Message, "absolute MCP command") {
			t.Fatalf("unresolved command emitted runnable snippet: %+v", r)
		}
	}
}
