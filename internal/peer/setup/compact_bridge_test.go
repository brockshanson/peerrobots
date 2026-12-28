package setup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func TestCompactBridgeRewriteRefusesForeignJSONWithoutMutation(t *testing.T) {
	command := fakecli.Path(filepath.Join(t.TempDir(), "bin"), "peer")
	for _, shape := range []string{`{}`, `{"project":{}}`, "{\n  \"project\": {}\n}"} {
		for _, newline := range []string{"", "\n"} {
			path := filepath.Join(t.TempDir(), ".mcp.json")
			before := []byte(shape + newline)
			if !json.Valid(before) {
				t.Fatalf("invalid positive JSON fixture: %q", before)
			}
			if err := os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			if err := rewritePeerMCP(path, command); err == nil {
				t.Fatalf("foreign JSON accepted: %q", before)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("foreign compact JSON mutated")
			}
		}
	}
}

func TestCompactBridgeRewriteKnownPositive(t *testing.T) {
	command := fakecli.Path(filepath.Join(t.TempDir(), "bin"), "peer")
	for _, shape := range []string{`{"mcpServers":{"peer":{"command":"peer","args":["mcp-serve"]},"other":{"command":"preserve"}}}`, "{\n  \"mcpServers\": {\n    \"peer\": {\"command\": \"peer\", \"args\": [\"mcp-serve\"]},\n    \"other\": {\"command\": \"preserve\"}\n  }\n}"} {
		for _, newline := range []string{"", "\n"} {
			path := filepath.Join(t.TempDir(), ".mcp.json")
			if err := os.WriteFile(path, []byte(shape+newline), 0600); err != nil {
				t.Fatal(err)
			}
			if err := rewritePeerMCP(path, command); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkPeerMCP(data); err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Servers map[string]struct {
					Command string `json:"command"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Servers["peer"].Command != command || doc.Servers["other"].Command != "preserve" {
				t.Fatalf("rewrite lost peer path or foreign server: %s", data)
			}
		}
	}
}
