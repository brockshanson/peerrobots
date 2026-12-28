// Package mcpinstall renders manual MCP registration instructions for
// `peer install mcp`. It never reads or writes a host's configuration: host
// bridges own automatic registration (peer-setup), Claude Desktop has its
// Desktop Extension, and private configuration tables belong to their owning
// integration tooling. What this adds is each host's own shape, so a user
// does not have to translate a JSON stanza into TOML or a CLI line.
package mcpinstall

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	ServerName = "peer"
	platform   = goruntime.GOOS
)

type Outcome string

const (
	OutcomeWritten   Outcome = "written"
	OutcomeUnchanged Outcome = "unchanged"
	OutcomeDryRun    Outcome = "dry-run"
	OutcomeNoConfig  Outcome = "no-config"
)

// Runtimes are the hosts --runtime can name. "json" is the generic
// mcpServers stanza most JSON-configured clients accept, and the default.
var Runtimes = map[string]string{
	"json":           "generic mcpServers JSON stanza (the default)",
	"claude-code":    "Claude Code CLI: a `claude mcp add` command",
	"claude-desktop": "Claude Desktop: the Desktop Extension, or a claude_desktop_config.json stanza",
	"codex":          "Codex CLI: a [mcp_servers.peer] table for config.toml",
}

// RuntimeNames lists Runtimes sorted, for usage text.
func RuntimeNames() []string {
	names := make([]string, 0, len(Runtimes))
	for n := range Runtimes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// UnknownRuntimeError names a --runtime value this package cannot render.
type UnknownRuntimeError struct{ Runtime string }

func (e UnknownRuntimeError) Error() string {
	return fmt.Sprintf("unknown runtime %q (supported: %s)", e.Runtime, strings.Join(RuntimeNames(), ", "))
}

type Options struct {
	Getenv      func(string) string
	HomeDir     func() (string, error)
	PeerCommand string
	Runtime     string
	DryRun      bool
}

type Result struct {
	Outcome    Outcome
	ServerName string
	ConfigPath string
	// PreviewJSON is the registration snippet in the runtime's own format
	// (JSON, TOML or a shell command, despite the historical name).
	PreviewJSON string
	Message     string
}

const envNotes = `ENVIRONMENT
  PEERROBOTS_DIR=<dir>       where records are kept (default .peerrobots at the
                             project root)
  PEER_MCP_EXPERIMENTAL=1    list the experimental tools too
  MAX_MCP_OUTPUT_TOKENS=<n>  the host's limit per result (default 25000)

ARGUMENTS
  --allow-workdir <dir>      a project folder calls may use; repeatable. Needed
                             when the host has no project folder of its own`

func Install(opts Options) (Result, error) {
	runtime := opts.Runtime
	if runtime == "" {
		runtime = "json"
	}
	if _, ok := Runtimes[runtime]; !ok {
		return Result{}, UnknownRuntimeError{Runtime: opts.Runtime}
	}
	command := opts.PeerCommand
	if !filepath.IsAbs(command) {
		return Result{Outcome: OutcomeNoConfig, ServerName: ServerName, Message: "peer is not beside peer-setup or on PATH. Install it, then plan again to get an absolute MCP command."}, nil
	}
	snippet, intro, after, err := render(runtime, command)
	if err != nil {
		return Result{}, err
	}
	message := fmt.Sprintf("%s\n\n%s\n\n%s\n\n%s\n\nNothing was changed.", intro, snippet, after, envNotes)
	return Result{Outcome: OutcomeNoConfig, ServerName: ServerName, PreviewJSON: snippet, Message: message}, nil
}

func jsonStanza(command string) (string, error) {
	stanza := map[string]any{"mcpServers": map[string]any{ServerName: map[string]any{"command": command, "args": []string{"mcp-serve"}}}}
	raw, err := json.MarshalIndent(stanza, "", "  ")
	return string(raw), err
}

func render(runtime, command string) (snippet, intro, after string, err error) {
	switch runtime {
	case "codex":
		snippet = fmt.Sprintf("[mcp_servers.%s]\ncommand = %s\nargs = [\"mcp-serve\"]", ServerName, tomlString(command))
		intro = "Add to ~/.codex/config.toml, or $CODEX_HOME/config.toml:"
		after = "Then start a new Codex session. Environment variables go in an\n[mcp_servers.peer.env] table. To install the plugin instead:\npeer-setup plan --preset codex"
	case "claude-code":
		snippet = fmt.Sprintf("claude mcp add --scope user %s -- %s mcp-serve", ServerName, shellQuote(platform, command))
		intro = "Run once in " + shelltext.Terminal(platform) + ":"
		after = "Environment variables go before the server name, as -e NAME=value.\nCheck it with claude mcp list. Remove it with claude mcp remove --scope user peer.\nTo install the plugin instead: peer-setup plan --preset claude"
	case "claude-desktop":
		snippet, err = jsonStanza(command)
		intro = "Open peer.mcpb from the release to install the Desktop Extension. Or add this\nto claude_desktop_config.json (Settings → Developer → Edit Config), with\n\"--allow-workdir\", \"<project-dir>\" in args for each project:"
		after = "Then quit and reopen Claude Desktop. To uninstall, remove the entry, or the\nextension under Settings → Extensions."
	default:
		snippet, err = jsonStanza(command)
		intro = "Add to your MCP client's configuration:"
		after = "For Claude or Codex, peer-setup detect finds the host and\npeer-setup plan --preset claude (or codex) sets it up. To print the entry in the\nhost's own format, add --runtime claude-code, claude-desktop or codex."
	}
	return snippet, intro, after, err
}

func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// shellQuote quotes s for the platform's shell when it needs quoting.
func shellQuote(platform, s string) string {
	safe := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:=@%", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return shelltext.Quote(platform, s)
}
