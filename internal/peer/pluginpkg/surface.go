package pluginpkg

// Surface is where a host LIVES ON THIS MACHINE, as opposed to Layout,
// which is where files live INSIDE a plugin directory once emitted.
//
// These are two genuinely different questions and they need two structs.
// They do NOT need two inventories, and that distinction is the whole
// reason this file sits in pluginpkg rather than in internal/peer/setup
// where its only consumer lives: peer-setup must read this package's
// host table rather than grow a parallel host list of its own, since
// "adding a host" should cost one table entry, and a second inventory
// somewhere else is exactly the duplicate that would defeat it. So: one
// package, two tables, the same keys, and TestSurfacesAndLayoutsAgree
// fails the build if they ever drift apart.
//
// Everything in a Surface is a MEASURED fact about a host as it exists on
// disk, not a guess about a host's plugin conventions. Where a fact was
// not measured, the field is absent and detection reports "unknown"
// rather than inventing a plausible default — the same discipline
// Layout.HookEvents enforces by refusing an undeclared event.
type Surface struct {
	// ID is the host identifier, matching Layouts' key where the host has
	// a Layout at all.
	ID string

	// Display is the human name for receipts and terminal output.
	Display string

	// ConfigDirEnv is the environment variable that relocates this host's
	// configuration directory, or "" if the host has no such override.
	//
	// The empty case is real and load-bearing, not a gap: agy has no
	// documented config-dir variable, so $HOME is its ONLY isolation
	// mechanism — unlike Claude and Codex, agy cannot be isolated on a
	// machine already running something else. Detection reports that as a
	// property of the host, so a caller can tell "this host cannot be
	// isolated in place" from "nobody looked."
	ConfigDirEnv string

	// ConfigDirRel is the default configuration directory relative to the
	// user's home directory, used when ConfigDirEnv is unset or empty.
	ConfigDirRel string

	// Command is the host CLI's command name, resolved through PATH.
	Command string

	// VersionArgs are the arguments that make Command print its version.
	VersionArgs []string
}

// Surfaces is the host-location table, keyed exactly like Layouts.
//
// Measured 2026-08-19/20 against claude-code 2.1.238, codex 0.146.0, and
// agy 1.1.15. A claim here about external tool behavior carries the
// version it was measured against; re-measure rather than assume when
// those versions move.
var Surfaces = map[string]Surface{
	"claude": {
		ID:           "claude",
		Display:      "Claude Code",
		Command:      "claude",
		VersionArgs:  []string{"--version"},
		ConfigDirEnv: "CLAUDE_CONFIG_DIR",
		ConfigDirRel: ".claude",
	},
	"codex": {
		ID:           "codex",
		Display:      "Codex CLI",
		Command:      "codex",
		VersionArgs:  []string{"--version"},
		ConfigDirEnv: "CODEX_HOME",
		ConfigDirRel: ".codex",
	},
	"agy": {
		ID:           "agy",
		Display:      "Antigravity CLI (agy)",
		Command:      "agy",
		VersionArgs:  []string{"--version"},
		ConfigDirEnv: "",
		ConfigDirRel: ".gemini",
	},
}

// HandMaintainedHosts names the Surfaces entries that deliberately have NO
// Layout, with the reason. A host reaches this map only by decision, and
// TestSurfacesAndLayoutsAgree treats membership as the only acceptable
// explanation for the asymmetry — so "we forgot to add a Layout" and "this
// host ships differently on purpose" cannot be confused for each other.
var HandMaintainedHosts = map[string]string{
	"codex": "ships as the checked-in marketplace tree at integrations/codex/, rather than through peer plugin emit",
}
