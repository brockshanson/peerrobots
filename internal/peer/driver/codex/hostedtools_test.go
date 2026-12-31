package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestACompanySettingThatTurnsAHostedToolOnIsRecognized(t *testing.T) {
	for text, stops := range map[string]bool{
		"web_search = \"live\"":                                    true,
		"web_search = \"\"\"live\"\"\"":                            true,
		"[features]\n\"image_generation\" = true":                  true,
		"features.image_generation = true":                         true,
		"features = { a = false, image_generation = true }":        true,
		"features = { image_generation = true }":                   true,
		"features = { web_search_request = true }":                 true,
		"features = {\n image_generation = true,\n}":               true,
		"\"features\".'image_generation' = true":                   true,
		"\"\\u0077eb_search\" = \"live\"":                          true,
		"[features]\nimage_generation = { enabled = true }":        true,
		"features = { image_generation = true":                     true,
		"x = \"\"\"\nimage_generation = true\n\"\"\"":              false,
		"x = '''\nweb_search = \"live\"\n'''":                      false,
		"x = [\"image_generation = true\"]":                        false,
		"# features = { image_generation = true }":                 false,
		"features = { image_generation = false }":                  false,
		"[features]\nweb_search_request = true # for the team":     true,
		"web_search = \"disabled\"\n[tools.web_search]\nx = 1":     false,
		"# web_search = \"live\"":                                  false,
		"allowed_web_search_modes = [\"live\"]":                    false,
		"[mcp_servers.web_search]\ncommand = \"x\"":                false,
		"[profiles.r]\nweb_search = \"live\"":                      false,
		"developer_instructions = \"set image_generation = true\"": false,
		"[features]\nimage_generation = false":                     false,
	} {
		for _, name := range []string{"managed_config.toml", "requirements.toml"} {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if why := widenedBy(dir, false, false); (why != "") != stops {
				t.Errorf("%s with %q: %q", name, text, why)
			}
		}
	}
	if why := widenedBy(t.TempDir(), false, false); why != "" {
		t.Errorf("no settings: %q", why)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "requirements.toml"), []byte("features = { web_search_request = true }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if why := widenedBy(dir, true, false); why != "" {
		t.Errorf("a job with web search on: %q", why)
	}
}

func TestPromiseACompanySettingThatPassesOverPeersProxyIsRecognized(t *testing.T) {
	for text, stops := range map[string]bool{
		"[permissions.network]\nallow_upstream_proxy = false":          true,
		"permissions = { network = { allow_upstream_proxy = false } }": true,
		"[experimental_network]\nallow_upstream_proxy = false":         true,
		"[permissions.network]\nallow_upstream_proxy = true":           false,
		"[permissions.network]\nenabled = true":                        false,
		"[permissions.peer.network]\nallow_upstream_proxy = false":     true,
		"[features.network_proxy]\nallow_upstream_proxy = false":       true,
		"[mcp_servers.x.env]\nallow_upstream_proxy = false":            false,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "requirements.toml"), []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if why := widenedBy(dir, false, true); (why != "") != stops {
			t.Errorf("%q: %q", text, why)
		}
		if why := widenedBy(dir, false, false); why != "" {
			t.Errorf("%q without sites: %q", text, why)
		}
	}
}

func TestOnlyTheKnownNoticePassesWithoutASeverity(t *testing.T) {
	const notice = "`[features].web_search_request` is deprecated because web search is enabled by default. (Set `web_search`.)"
	for _, c := range []struct {
		message, severity string
		fails             bool
	}{{notice, "", false}, {notice, "warning", false}, {notice, "error", true}, {"the sandbox did not start", "", true}, {"x " + notice, "", true}} {
		line, err := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]string{"type": "error", "message": c.message, "severity": c.severity}})
		if err != nil {
			t.Fatal(err)
		}
		if got := parseJSONLEvents(line).failure; (got != "") != c.fails {
			t.Errorf("%q, severity %q: failure %q", c.message, c.severity, got)
		}
	}
}
