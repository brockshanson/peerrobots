package pluginpkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteClaudeMarketplace(t *testing.T) {
	root := t.TempDir()
	pluginOut := filepath.Join(root, "plugins", "peer")
	payload := repoPayloadDir(t)
	if _, err := Emit(payload, "claude", pluginOut); err != nil {
		t.Fatalf("Emit: %v", err)
	}

	var mp ClaudeMarketplace
	mp.Name = "test-marketplace"
	mp.Owner.Name = "Test"
	mp.Metadata.Description = "test"
	mp.Metadata.Version = "1.0.0"
	entry := ClaudeMarketplacePluginEntry{Name: "peer", Description: "d", Version: "1.0.0", Source: "./plugins/peer"}
	entry.Author.Name = "PeerRobots"
	mp.Plugins = append(mp.Plugins, entry)

	if err := WriteClaudeMarketplace(root, mp); err != nil {
		t.Fatalf("WriteClaudeMarketplace: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(root, ".claude-plugin", "marketplace.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got ClaudeMarketplace
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "test-marketplace" {
		t.Errorf("name = %q", got.Name)
	}
	if len(got.Plugins) != 1 || got.Plugins[0].Source != "./plugins/peer" {
		t.Errorf("plugins entry wrong: %+v", got.Plugins)
	}
}

func TestWriteClaudeMarketplaceRejectsEmptyPluginList(t *testing.T) {
	root := t.TempDir()
	err := WriteClaudeMarketplace(root, ClaudeMarketplace{Name: "empty"})
	if err == nil {
		t.Fatal("expected an error for a marketplace with no plugins")
	}
}
