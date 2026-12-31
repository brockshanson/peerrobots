package claude

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestWebSearchIsTheOnlyToolARoleAdds(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, on := range []bool{false, true} {
			d := New(Config{})
			d.platform = platform
			offered := on && d.SearchWeb()
			if offered != on {
				t.Fatalf("%s: SearchWeb = %v", platform, offered)
			}
			for _, hide := range [][]string{nil, {"/srv/me/.ssh"}} {
				settings, err := settingsArgs(platform, hide, d.web)
				if err != nil {
					t.Fatal(err)
				}
				args := invocationArgsWith(d.toolArgs(), settings, "--tools=Bash", "--session-id", "s", "--tools=Bash")
				want := []string{"Read", "Glob", "Grep"}
				if offered {
					want = append(want, webSearchTool)
				}
				if got := offeredTools(args); !rosterMatches(got, want) {
					t.Errorf("%s on=%v: checks for %q, want %q", platform, on, got, want)
				}
				var parsed struct {
					Permissions struct{ Allow, Deny []string }
					Sandbox     map[string]any
				}
				if len(settings) > 1 {
					if err := json.Unmarshal([]byte(settings[1]), &parsed); err != nil {
						t.Fatal(err)
					}
				}
				if platform != "windows" && len(parsed.Sandbox) == 0 {
					t.Errorf("%s on=%v: the sandbox settings are gone: %q", platform, on, settings)
				}
				if slices.Equal(parsed.Permissions.Allow, []string{webSearchTool}) != offered || (len(parsed.Permissions.Deny) > 0) != (hide != nil) {
					t.Errorf("%s on=%v hide=%v: %+v", platform, on, hide, parsed.Permissions)
				}
				if strings.Contains(strings.Join(d.toolArgs(), " "), "WebFetch") {
					t.Error("the page reader is offered")
				}
			}
		}
	}
}

func TestTheWebSearchNoteFitsTheJob(t *testing.T) {
	for _, hire := range []bool{false, true} {
		d := New(Config{WorkspaceWrite: hire})
		d.web = true
		if text := d.searchNote(); !strings.HasSuffix(text, map[bool]string{false: "leaves out WebFetch and every shell", true: "leaves out WebFetch"}[hire]) {
			t.Errorf("hire %t: %s", hire, text)
		}
	}
}
