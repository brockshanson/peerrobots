package codex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

var (
	searchSettings = []string{"web_search", "web_search_request", "web_search_cached", "standalone_web_search"}
	imageSettings  = []string{"image_generation", "imagegenext"}
	otherTables    = []string{"mcp_servers", "profiles", "model_providers"}
)

const deprecatedSearch = "`[features].web_search_request` is deprecated because web search is enabled by default."

func named(names []string, key string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(name, key) })
}

func turnsOn(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return named([]string{"live", "cached", "indexed"}, v)
	case map[string]any:
		return turnsOn(v["enabled"]) || turnsOn(v["mode"])
	}
	return false
}

func anySetting(table map[string]any, names []string) bool {
	for key, value := range table {
		if inner, ok := value.(map[string]any); named(names, key) && turnsOn(value) || ok && anySetting(inner, names) {
			return true
		}
	}
	return false
}

func passesOver(table map[string]any) bool {
	for key, value := range table {
		if inner, ok := value.(map[string]any); value == false && strings.EqualFold(key, "allow_upstream_proxy") || ok && passesOver(inner) {
			return true
		}
	}
	return false
}

func widenedBy(settings string, web, sites bool) string {
	for _, name := range []string{"managed_config.toml", "requirements.toml"} {
		file := filepath.Join(settings, name)
		text, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var table map[string]any
		if err == nil {
			err = toml.Unmarshal(text, &table)
		}
		for _, other := range otherTables {
			delete(table, other)
		}
		switch {
		case err != nil:
			return "peer can't read the company settings for Codex in " + file
		case !web && anySetting(table, searchSettings):
			return "the company settings in " + file + " turn web search on, and this job has it off"
		case anySetting(table, imageSettings):
			return "the company settings in " + file + " turn image generation on, which peer keeps off"
		case sites && passesOver(table):
			return "the company settings in " + file + " have `allow_upstream_proxy = false`, so Codex would go around the proxy that holds this job to its sites"
		}
	}
	return ""
}
