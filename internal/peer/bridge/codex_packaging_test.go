package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const codexCapabilityDocPath = "../../../integrations/codex/marketplace/peer/" + CapabilityDocumentPath

func TestCodexPluginCapabilityDocConforms(t *testing.T) {
	data, err := os.ReadFile(filepath.FromSlash(codexCapabilityDocPath))
	if err != nil {
		t.Fatalf("read %s: %v", codexCapabilityDocPath, err)
	}
	var doc CapabilityDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode %s: %v", codexCapabilityDocPath, err)
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("Codex plugin capability document is invalid: %v", err)
	}
	if !doc.MeetsFloor() {
		t.Fatal("Codex plugin capability document does not meet the minimum viable floor (consult tool + inline_result) — peer-setup would refuse this as a failed install, not a degraded one")
	}
	if doc.Host.ID != "codex-cli" {
		t.Errorf("Codex plugin capability document host.id = %q, want \"codex-cli\"", doc.Host.ID)
	}
	for _, tool := range doc.Tools {
		if tool.Intent == IntentHarvest {
			t.Errorf("Codex plugin capability document declares a harvest tool, but no `peer harvest` CLI verb exists — this simulates an unsupported capability")
		}
	}
}

const codexMarketplaceRoot = "../../../integrations/codex/marketplace"

var codexMarketplaceManifestPaths = []string{
	".agents/plugins/marketplace.json",
	".agents/plugins/api_marketplace.json",
	".claude-plugin/marketplace.json",
	".cursor-plugin/marketplace.json",
}

func TestCodexMarketplaceManifestExists(t *testing.T) {
	var found string
	for _, rel := range codexMarketplaceManifestPaths {
		if _, err := os.Stat(filepath.Join(filepath.FromSlash(codexMarketplaceRoot), filepath.FromSlash(rel))); err == nil {
			found = rel
			break
		}
	}
	if found == "" {
		t.Fatalf("no marketplace manifest under %s at any path codex accepts (%v) — codex will refuse the whole directory with \"marketplace root does not contain a supported manifest\" and the package is uninstallable by every documented route", codexMarketplaceRoot, codexMarketplaceManifestPaths)
	}

	data, err := os.ReadFile(filepath.Join(filepath.FromSlash(codexMarketplaceRoot), filepath.FromSlash(found)))
	if err != nil {
		t.Fatalf("read %s: %v", found, err)
	}
	var manifest struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name   string `json:"name"`
			Source struct {
				Source string `json:"source"`
				Path   string `json:"path"`
			} `json:"source"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("decode %s: %v", found, err)
	}

	if manifest.Name != "peerrobots" {
		t.Errorf("%s declares marketplace name %q, want \"peerrobots\" — the README documents `peer@peerrobots` and [marketplaces.peerrobots]", found, manifest.Name)
	}

	var peer *struct {
		Name   string `json:"name"`
		Source struct {
			Source string `json:"source"`
			Path   string `json:"path"`
		} `json:"source"`
	}
	for i := range manifest.Plugins {
		if manifest.Plugins[i].Name == "peer" {
			peer = &manifest.Plugins[i]
			break
		}
	}
	if peer == nil {
		t.Fatalf("%s lists no plugin named \"peer\"; the manifest can be present and still leave nothing to install", found)
	}
	if peer.Source.Source != "local" {
		t.Errorf("%s: peer source.source = %q, want \"local\" — this package is a local marketplace, not a git or npm one", found, peer.Source.Source)
	}

	target := filepath.Join(filepath.FromSlash(codexMarketplaceRoot), filepath.FromSlash(peer.Source.Path))
	if _, err := os.Stat(filepath.Join(target, ".codex-plugin", "plugin.json")); err != nil {
		t.Errorf("%s: peer source.path %q does not resolve to a plugin directory (no .codex-plugin/plugin.json at %s): %v", found, peer.Source.Path, target, err)
	}
}
