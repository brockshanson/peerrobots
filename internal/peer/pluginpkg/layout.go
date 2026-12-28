// Package pluginpkg implements the host-neutral plugin payload and the
// per-host manifest emitter: agy's plugin format takes the same five
// components a Claude Code plugin takes — skills/commands, an MCP server
// registration, hooks, and (agy only) a rules slot — and differs from
// Claude's in exactly four file paths, none of which touch content. So this
// package holds one host-neutral payload (plugin/payload/) plus a small,
// data-driven table of per-host file layouts; emitting a plugin for a new
// host is adding one Layout entry, never touching the payload or a second
// copy of it. A new host's bridge is expected to add its Layout entry here
// rather than fork this package.
package pluginpkg

// Layout is everything that differs between hosts for an otherwise
// identical plugin payload — including behavioral differences, not only
// paths or shell expressions: hook EVENT NAMES are host vocabulary too.
// The payload names its reconcile hook (session-reconcile.sh)
// "SessionStart", which is a Claude Code lifecycle event; agy's are
// PreInvocation/PostInvocation/Stop. Emitting the payload's event name
// verbatim would produce an agy plugin that passes `agy plugin validate`,
// installs, and whose hook silently never fires — a green validate with no
// signal, which no path-only validator can catch. HookEvents exists so a
// host's event vocabulary is declared data, and so an undeclared event is a
// refusal rather than a silent no-op.
type Layout struct {
	// ID is the host identifier this layout targets, e.g. "claude". It is
	// also the value that will appear in a receipt's host-authored
	// host.id field for engagements this host's bridge composes
	// (engagement-receipt.v1.json), though this package does not write
	// receipts itself.
	ID string

	// ManifestPath is where the plugin manifest lives, relative to the
	// plugin root. Claude: ".claude-plugin/plugin.json". agy: "plugin.json".
	ManifestPath string

	// MCPConfigPath is where the MCP server registration lives, relative
	// to the plugin root. Claude: ".mcp.json". agy: "mcp_config.json".
	// The CONTENT at this path (an {"mcpServers": {...}} map) is
	// identical across hosts — only the path differs.
	MCPConfigPath string

	// HooksConfigPath is where the hook definitions live, relative to the
	// plugin root. Claude: "hooks/hooks.json". agy: "hooks.json".
	HooksConfigPath string

	// RulesPath is where always-loaded rule/context text lives, relative
	// to the plugin root. Empty means the host has no such slot — Claude
	// has none; agy: "rules/AGENTS.md". When empty, Emit does not write
	// the payload's rules/AGENTS.md at all, rather than placing it
	// somewhere the host would read it as ordinary prose.
	RulesPath string

	// PluginRootVar is the shell expression a hook command in this host
	// substitutes for "its own plugin directory" at hook-invocation time.
	// The payload's hooks.json carries the literal placeholder
	// "{{PLUGIN_ROOT}}" in every command string; Emit replaces it with
	// this value so the SAME hook definition resolves correctly under
	// whichever host loaded it.
	PluginRootVar string

	// HookEvents translates the payload's canonical hook event names into
	// this host's vocabulary. It has THREE states, and the
	// distinction between the second and third is the entire point:
	//
	//   "SessionStart": "SessionStart"  — translated; emitted under that name.
	//   "SessionStart": ""              — this host has NO equivalent event.
	//                                     Emit drops the hook DELIBERATELY and
	//                                     reports the omission to the caller,
	//                                     so "the agy bridge ships without a
	//                                     SessionStart hook" is a stated
	//                                     decision someone can read, not an
	//                                     accident.
	//   (key absent)                    — UNDECLARED. Emit REFUSES.
	//
	// An absent key means nobody has decided what this event means on this
	// host, and that is exactly the state that shipped the silent no-op. A
	// map that merely lacked an entry would degrade to "emit it verbatim and
	// hope", which is the defect. Refusing costs one line of data per event
	// per host and cannot fail quietly.
	HookEvents map[string]string

	// WindowsExecHooks says this host runs exec-form hooks ({command, args},
	// no shell) on windows, so a payload hook's windowsExec replacement is
	// used there. Measured for Claude Code only
	// (code.claude.com/docs/en/hooks, read 2026-10-08); a host without it
	// keeps the shell form on every OS.
	WindowsExecHooks bool
}

// Layouts is the data-driven table Emit consults. Adding a second host is
// adding one entry here — see the package doc.
var Layouts = map[string]Layout{
	"claude": {
		ID:               "claude",
		ManifestPath:     ".claude-plugin/plugin.json",
		MCPConfigPath:    ".mcp.json",
		HooksConfigPath:  "hooks/hooks.json",
		RulesPath:        "",
		PluginRootVar:    "${CLAUDE_PLUGIN_ROOT}",
		HookEvents:       map[string]string{"SessionStart": "SessionStart"},
		WindowsExecHooks: true,
	},
	"agy": {
		ID:              "agy",
		ManifestPath:    "plugin.json",
		MCPConfigPath:   "mcp_config.json",
		HooksConfigPath: "hooks.json",
		RulesPath:       "rules/AGENTS.md",
		PluginRootVar:   ".",
		HookEvents:      map[string]string{"SessionStart": ""},
	},
}
