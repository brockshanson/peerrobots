package mcpinstall

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

var looksLikeInternalReference = regexp.MustCompile(`(?:PeerRobots|peerrobots)-[a-z0-9]{2,6}\b|/(?:Users|home)/[^/\s]+`)

func fixtureAbsolutePeerCommand(parts ...string) string {
	root := "/opt"
	if runtime.GOOS == "windows" {
		root = `C:\PeerFixture`
	}
	return filepath.Join(append([]string{root}, parts...)...)
}

func TestManualRegistrationNeverWritesPrivateTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "servers.json")
	command := fixtureAbsolutePeerCommand("bin", "peer")
	before := []byte(`{"project":{}}`)
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{false, true} {
		r, err := Install(Options{PeerCommand: command, DryRun: dry, Getenv: func(string) string { return path }})
		if err != nil {
			t.Fatal(err)
		}
		if r.Outcome != OutcomeNoConfig || r.ConfigPath != "" {
			t.Fatalf("manual registration claimed installation: %+v", r)
		}
		var d struct {
			Servers map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal([]byte(r.PreviewJSON), &d); err != nil {
			t.Fatal(err)
		}
		if d.Servers["peer"].Command != command {
			t.Fatal("manual stanza lost absolute peer command")
		}
		if !strings.Contains(r.Message, "Nothing was changed.") {
			t.Fatal("manual registration lacks honest status")
		}
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != string(before) {
			t.Fatal("private table mutated")
		}
		if strings.Contains(r.Message, "centralized") {
			t.Fatal("private wording leaked: centralized")
		}
		if m := looksLikeInternalReference.FindString(r.Message); m != "" {
			t.Fatalf("internal reference or home path leaked (%q): %s", m, r.Message)
		}
	}
}

func TestRuntimeRendersTheHostsOwnFormat(t *testing.T) {
	cmd := fixtureAbsolutePeerCommand("My Tools", "peer")
	for _, tt := range []struct {
		runtime string
		want    []string
	}{
		{"", []string{`"mcpServers"`, `"command": ` + strconv.Quote(cmd)}},
		{"json", []string{`"mcpServers"`}},
		{"codex", []string{"[mcp_servers.peer]", "command = " + tomlString(cmd), `args = ["mcp-serve"]`}},
		{"claude-code", []string{"claude mcp add --scope user peer -- " + shellQuote(platform, cmd) + " mcp-serve"}},
		{"claude-desktop", []string{`"mcpServers"`}},
	} {
		r, err := Install(Options{PeerCommand: cmd, Runtime: tt.runtime})
		if err != nil {
			t.Fatalf("%q: %v", tt.runtime, err)
		}
		for _, w := range tt.want {
			if !strings.Contains(r.PreviewJSON, w) {
				t.Errorf("%q snippet lacks %q:\n%s", tt.runtime, w, r.PreviewJSON)
			}
		}
		for _, w := range []string{"PEERROBOTS_DIR", "PEER_MCP_EXPERIMENTAL", "MAX_MCP_OUTPUT_TOKENS", "--allow-workdir", "Nothing was changed."} {
			if !strings.Contains(r.Message, w) {
				t.Errorf("%q message lacks %q", tt.runtime, w)
			}
		}
	}
	codex, _ := Install(Options{PeerCommand: cmd, Runtime: "codex"})
	if strings.Contains(codex.PreviewJSON, "{") {
		t.Errorf("codex got JSON, not TOML:\n%s", codex.PreviewJSON)
	}
	desktop, _ := Install(Options{PeerCommand: cmd, Runtime: "claude-desktop"})
	if !strings.Contains(desktop.Message, "Desktop Extension") || !strings.Contains(desktop.Message, "Settings → Extensions") {
		t.Errorf("claude-desktop does not point at the extension:\n%s", desktop.Message)
	}
}

func TestUnknownRuntimeIsRefused(t *testing.T) {
	_, err := Install(Options{PeerCommand: "/opt/peer", Runtime: "bogus"})
	var unknown UnknownRuntimeError
	if !errors.As(err, &unknown) || !strings.Contains(err.Error(), "claude-desktop") {
		t.Fatalf("bogus runtime accepted or unlisted: %v", err)
	}
}

func TestTOMLStringEscapesWindowsPaths(t *testing.T) {
	if got := tomlString(`C:\Users\a "b"\peer.exe`); got != `"C:\\Users\\a \"b\"\\peer.exe"` {
		t.Fatalf("tomlString = %s", got)
	}
	if got := shellQuote("windows", `C:\a\it's.exe`); got != `'C:\a\it''s.exe'` {
		t.Fatalf("shellQuote on Windows = %s", got)
	}
	if got := shellQuote("linux", `/a/it's`); got != `'/a/it'\''s'` {
		t.Fatalf("shellQuote = %s", got)
	}
}
