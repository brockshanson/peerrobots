package claude

import (
	"encoding/json"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

var measuredPlatforms = map[string]bool{"darwin": true, "linux": true}

const measuredPlatform = "darwin"

const sandboxSettingsJSON = `{` + sandboxSettingsBody + `}`

const sandboxSettingsBody = `"sandbox":{` +
	`"enabled":true,` +
	`"failIfUnavailable":true,` +
	`"allowUnsandboxedCommands":false,` +
	`"autoAllowBashIfSandboxed":false,` +
	`"network":{"allowedDomains":[],"deniedDomains":[],"strictAllowlist":true}` +
	`}`

func sandboxArgs(platform string) []string {
	if !measuredPlatforms[platform] {
		return nil
	}
	return []string{"--settings", sandboxSettingsJSON}
}

func hiddenRules(files hidden.Files) ([]string, error) {
	rules, err := files.Rules("")
	for i, rule := range rules {
		rules[i] = hidden.Pattern(rule)
	}
	return rules, err
}

// In Claude's rules //x is the absolute path /x, and //c/x is C:\x.
func settingsArgs(platform string, hide []string, web bool) ([]string, error) {
	permissions := map[string]any{}
	if web {
		permissions["allow"] = []string{webSearchTool}
	}
	var deny []string
	for _, p := range hide {
		if platform == "windows" && len(p) > 1 && p[1] == ':' {
			p = "/" + strings.ToLower(p[:1]) + p[2:]
		}
		deny = append(deny, "Read(/"+p+")", "Read(/"+p+"/**)")
	}
	if len(deny) > 0 {
		permissions["deny"] = deny
	}
	if len(permissions) == 0 {
		return sandboxArgs(platform), nil
	}
	rules, err := json.Marshal(permissions)
	if err != nil {
		return nil, err
	}
	settings := `"permissions":` + string(rules)
	if measuredPlatforms[platform] {
		settings = sandboxSettingsBody + "," + settings
	}
	args := []string{"--settings", "{" + settings + "}"}
	if len(deny) > 0 && measuredPlatforms[platform] {
		args = append(append(args, "--disallowedTools"), deny...)
	}
	return args, nil
}

func sandboxEnforced(platform string) bool { return len(sandboxArgs(platform)) > 0 }
