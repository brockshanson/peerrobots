package gemini

import (
	"fmt"
	"strings"
	"testing"
)

func unsafePlainScalars(md []byte) []string {
	body := strings.TrimPrefix(string(md), "---\n")
	front, _, ok := strings.Cut(body, "\n---\n")
	if !ok {
		return []string{"no closing --- frontmatter fence"}
	}
	var bad []string
	for _, line := range strings.Split(front, "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "-") {
			continue
		}
		_, val, ok := strings.Cut(line, ": ")
		if !ok || strings.HasPrefix(val, `"`) || strings.HasPrefix(val, `'`) {
			continue
		}
		if strings.Contains(val, ": ") || strings.Contains(val, " #") || strings.HasSuffix(val, ":") {
			bad = append(bad, line)
		}
	}
	return bad
}

func TestAgentFrontmatter_ScalarsParseAsYAML(t *testing.T) {
	old := fmt.Sprintf("---\nname: x\ndescription: %s\nmainAgent: true\n---\n\nbody\n", agentDescription)
	if len(unsafePlainScalars([]byte(old))) == 0 {
		t.Fatal("checker missed the pre-sample0094 unquoted description; it cannot certify the fix")
	}

	for _, mode := range []fenceMode{fenceReadOnly, fenceWorkspaceWrite} {
		md := wantAgentFrontmatter(mode, "3f9a1b2c-4d5e-4f60-8a7b-9c1d2e3f4a5b")
		if bad := unsafePlainScalars(md); len(bad) > 0 {
			t.Errorf("mode %v: frontmatter lines agy cannot parse (agent would be silently dropped): %q", mode, bad)
		}
	}
}

func TestToolsForMode_NamesToolsNotPermissionActions(t *testing.T) {
	permissionActions := map[string]string{"command": "run_command", "read_url": "read_url_content"}
	for _, mode := range []fenceMode{fenceReadOnly, fenceWorkspaceWrite} {
		for _, tool := range toolsForMode(mode) {
			if want, ok := permissionActions[tool]; ok {
				t.Errorf("mode %v lists permission action %q; the tool is %q", mode, tool, want)
			}
		}
	}
}
