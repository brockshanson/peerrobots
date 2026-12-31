package pluginpkg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

// ClaudeMarketplace is the Claude-specific "private marketplace" wrapper
// (.claude-plugin/marketplace.json) around one or more emitted plugins.
// This is deliberately not part of the host-neutral Layout/Emit surface:
// the marketplace concept, and this exact JSON shape, are Claude Code's own
// (agy's distribution counterpart is `plugin install <target>` / `plugin
// link`, not a marketplace manifest file) — a Claude-only emitter step
// layered on top of the neutral core.
type ClaudeMarketplace struct {
	Name  string `json:"name"`
	Owner struct {
		Name string `json:"name"`
	} `json:"owner"`
	Metadata struct {
		Description string `json:"description"`
		Version     string `json:"version"`
	} `json:"metadata"`
	Plugins []ClaudeMarketplacePluginEntry `json:"plugins"`
}

// ClaudeMarketplacePluginEntry is one plugin's marketplace listing. Source
// is a path relative to the marketplace root (Claude Code's own
// convention, matching the public openai-codex marketplace's shape:
// "./plugins/<name>").
type ClaudeMarketplacePluginEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Author      struct {
		Name string `json:"name"`
	} `json:"author"`
	Source string `json:"source"`
}

// WriteClaudeMarketplace writes .claude-plugin/marketplace.json under
// marketplaceRoot, listing one plugin entry whose source is
// pluginDirRelToMarketplace (e.g. "./plugins/peer"). It does not write the
// plugin itself — call Emit(payloadDir, "claude", <marketplaceRoot>/<rel>)
// separately, matching the public openai-codex marketplace's layout
// (.claude-plugin/marketplace.json at the repo root, the plugin under
// plugins/<name>/).
func WriteClaudeMarketplace(marketplaceRoot string, mp ClaudeMarketplace) error {
	if len(mp.Plugins) == 0 {
		return fmt.Errorf("pluginpkg: marketplace %q declares no plugins", mp.Name)
	}
	data, err := json.MarshalIndent(mp, "", "  ")
	if err != nil {
		return fmt.Errorf("pluginpkg: marshal marketplace.json: %w", err)
	}
	data = append(data, '\n')
	dst := filepath.Join(marketplaceRoot, ".claude-plugin", "marketplace.json")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("pluginpkg: create marketplace dir: %w", err)
	}
	if err := fsutil.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("pluginpkg: write marketplace.json: %w", err)
	}
	return validateEmittedNoParentRefs(marketplaceRoot)
}

// WriteClaudeMarketplaceFor composes the marketplace envelope for one
// already-emitted plugin: it reads the plugin's own manifest for the
// fields the envelope duplicates, computes the plugin's source path
// relative to the marketplace root, and writes the result.
//
// It exists so that the two callers that need this — `peer plugin emit
// --marketplace` and peer-setup's apply — derive the envelope the same
// way. A second hand-rolled copy in setup would be a second thing to keep
// in step with Claude Code's format, which is precisely the drift
// Surfaces' doc comment argues against.
func WriteClaudeMarketplaceFor(marketplaceRoot, pluginDir, name, owner string) error {
	manifestPath := filepath.Join(pluginDir, ".claude-plugin", "plugin.json")
	data, err := fsutil.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("pluginpkg: read emitted manifest for marketplace entry: %w", err)
	}
	var m struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
		Author      struct {
			Name string `json:"name"`
		} `json:"author"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("pluginpkg: parse emitted manifest: %w", err)
	}
	rel, err := filepath.Rel(marketplaceRoot, pluginDir)
	if err != nil {
		return fmt.Errorf("pluginpkg: plugin directory must be reachable from the marketplace root: %w", err)
	}
	var mp ClaudeMarketplace
	mp.Name = name
	mp.Owner.Name = owner
	mp.Metadata.Description = m.Description
	mp.Metadata.Version = m.Version
	entry := ClaudeMarketplacePluginEntry{
		Name:        m.Name,
		Description: m.Description,
		Version:     m.Version,
		Source:      "./" + filepath.ToSlash(rel),
	}
	entry.Author.Name = m.Author.Name
	mp.Plugins = []ClaudeMarketplacePluginEntry{entry}
	return WriteClaudeMarketplace(marketplaceRoot, mp)
}
