// Package harness implements the TIER-2 (session-scoped) driver: Claude
// subagents launched natively from within a Claude Code session — the
// Agent tool, or an agent() call inside a Workflow — brought under the
// driver interface.
//
// Everything this package claims about what is structurally enforceable is
// measured, not argued. Two facts are PROBE-VERIFIED:
//
//   - A PreToolUse hook CAN deny an Agent-tool launch before the subagent
//     exists, under --permission-mode bypassPermissions (Probe A). The
//     payload names the tool "Agent", never "Task" — a settings.json
//     matcher keyed on "Task" fails open.
//   - No PreToolUse fires for an agent launched inside a Workflow (Probe
//     B). SubagentStop DOES fire for both launch paths, 1:1, including
//     Workflow-internal agents — capture is structurally provable for
//     both paths; fence/pre-launch enforcement is not.
//
// Per-slat conformance is therefore printed honestly rather than
// uniformly: "enforced" for an Agent-tool launch on the two slats the
// probe actually measured (fs, services — see DeriveCeiling), "honor" for
// everything a Workflow-internal launch touches, since no hook fires to
// enforce any of it pre-launch.
package harness

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

// DefaultAgentsDir is where subagent definitions live in a Claude Code
// project (the PreToolUse payload carries tool_input.subagent_type, which
// resolves to <DefaultAgentsDir>/<type>.md).
const DefaultAgentsDir = ".claude/agents"

// DefinitionSource names which rung of the resolution ladder produced a
// definition. It is not decoration: a fence claim must carry its
// provenance, and the three rungs do NOT carry equal evidentiary weight. The two file rungs read the
// same file Claude Code itself reads, so a ceiling derived from them is
// backed by the actual mechanism. The built-in rung is a transcription of
// documentation into Go, and a built-in's toolset can change with a Claude
// Code release with no local file changing — so it is the one source that
// can silently go stale, and DeriveCeiling refuses to claim `enforced` for
// anything derived from it.
type DefinitionSource string

const (
	// SourceProject is <payload.cwd>/.claude/agents/<type>.md — the
	// project definition. Strongest, and it wins over every other rung.
	SourceProject DefinitionSource = "project"
	// SourceUserHome is $HOME/.claude/agents/<type>.md — a user-global
	// definition. Same evidentiary strength as SourceProject (it is a
	// real file Claude Code reads), different scope. These entries may be
	// symlinks (e.g. from a dotfile manager); os.Open follows them, so no
	// extra handling is needed — but the follow is deliberate, not
	// incidental.
	SourceUserHome DefinitionSource = "user-home"
	// SourceBuiltin is the BuiltinAgentDefinitions table below — a
	// DOCUMENTATION-DERIVED source for the agent types that have no .md
	// file anywhere. Never file-derived; never `enforced`.
	SourceBuiltin DefinitionSource = "builtin"
)

// Closure records whether the tool set this definition describes is closed or
// open. Tool absence supports an enforced claim only for a closed world: a
// denylist over an extensible namespace cannot prove an unnamed tool is
// unreachable.
type Closure string

const (
	// ClosedAllowlist is a tools: frontmatter allowlist that Claude Code
	// resolves from a concrete agent definition file.
	ClosedAllowlist Closure = "closed-allowlist"
	// ObservedRoster is a tool roster reported by a live provider init record.
	ObservedRoster Closure = "observed-roster"
	// OpenDenylist is a subtractive list over an extensible tool namespace,
	// such as claude --disallowedTools.
	OpenDenylist Closure = "open-denylist"
)

// AgentDefinition is the subset of a .claude/agents/<type>.md frontmatter
// this package reads. Absent `tools:` means the subagent inherits every
// tool the parent session has (Claude Code's own convention) — the least
// restrictive case, so its ceiling is the least restrictive too. A literal
// `tools: *` is likewise a wildcard grant, never a one-item narrow allowlist.
type AgentDefinition struct {
	Type       string
	Restricted bool // an explicit tool allowlist (or denylist) is known
	// Closure is required. Its zero value is intentionally invalid rather
	// than silently treated as either a safe default or a closed roster.
	Closure Closure
	Tools   []string
	// Denied expresses the SUBTRACTIVE form some built-in agent types use
	// ("all tools except X, Y, Z"). When it is non-empty the definition's
	// allowlist is "everything not named here", and Tools is ignored.
	Denied []string
	// Source and SourcePath record which rung resolved this definition
	// and from where. SourcePath is empty for SourceBuiltin, which has no
	// path by construction — that emptiness is itself the provenance.
	Source     DefinitionSource
	SourcePath string
	// PersonaHash fingerprints the same file snapshot parsed for its fence.
	// Built-in definitions have no file content and retain a label fallback.
	PersonaHash string
}

// BuiltinAgentDefinitions is rung 3 of the resolution ladder: the agent
// types Claude Code ships with, which have no .md file in any agents
// directory and therefore hit no file rung.
//
// SOURCE, STATED PLAINLY SO IT CAN BE RE-CHECKED: each entry transcribes
// the tool grant Claude Code's own Agent-tool roster prints for that type
// (the `(Tools: ...)` clause in the available-agent-types listing injected
// into a session). That is documentation, not a file this repo can read at
// runtime, and it is version-coupled to the Claude Code release that
// printed it. Transcribed 2026-08-06 against the roster observed in this
// repo's sessions.
//
// SEEDING RULE: only types whose allowlist this repo can point at a
// source for are seeded. A type absent from this table
// falls through to the honest honorCeiling path with all three lookups
// named — that is the correct outcome, not a gap to be filled by guessing.
var BuiltinAgentDefinitions = map[string]*AgentDefinition{
	"general-purpose": {Type: "general-purpose", Restricted: false, Closure: ClosedAllowlist, Source: SourceBuiltin},
	"claude":          {Type: "claude", Restricted: false, Closure: ClosedAllowlist, Source: SourceBuiltin},

	"Explore": {Type: "Explore", Restricted: true, Closure: ClosedAllowlist, Source: SourceBuiltin,
		Denied: []string{"Agent", "Artifact", "ExitPlanMode", "Edit", "Write", "NotebookEdit"}},
	"Plan": {Type: "Plan", Restricted: true, Closure: ClosedAllowlist, Source: SourceBuiltin,
		Denied: []string{"Agent", "Artifact", "ExitPlanMode", "Edit", "Write", "NotebookEdit"}},

	"statusline-setup": {Type: "statusline-setup", Restricted: true, Closure: ClosedAllowlist, Source: SourceBuiltin,
		Tools: []string{"Read", "Edit"}},
}

// ResolveOptions configures the three-rung lookup.
type ResolveOptions struct {
	// ProjectAgentsDir is rung 1. Callers should pass an absolute path
	// derived from the PreToolUse payload's cwd — NOT a relative path
	// resolved against the hook subprocess's own working directory. Those
	// are usually equal, and the failure when they are not is silent and
	// permissive. Empty means DefaultAgentsDir.
	ProjectAgentsDir string
	// HomeAgentsDir is rung 2. Empty means $HOME/.claude/agents. Set it to
	// DisableHomeAgentsDir to skip the rung entirely (tests, and any
	// caller that must not read the invoking user's home).
	HomeAgentsDir string
	// Builtins is rung 3. Nil means BuiltinAgentDefinitions.
	Builtins map[string]*AgentDefinition
}

// DisableHomeAgentsDir skips rung 2. A sentinel rather than a bool because
// "" already means "use the default", and a test that forgets to set the
// field must not silently read the developer's real ~/.claude/agents.
const DisableHomeAgentsDir = "-"

// ResolveAgentDefinition walks the ladder: project file, then user-home
// file, then the built-in table. It ALWAYS returns the ordered list of
// lookups it attempted, resolved or not, so the caller can name them in a
// Detail string or on stderr — an unresolvable type must say what it
// looked for, not merely that it failed.
func ResolveAgentDefinition(agentType string, opts ResolveOptions) (*AgentDefinition, []string, error) {
	projectDir := opts.ProjectAgentsDir
	if projectDir == "" {
		projectDir = DefaultAgentsDir
	}
	homeDir := opts.HomeAgentsDir
	if homeDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			homeDir = filepath.Join(home, DefaultAgentsDir)
		} else {
			homeDir = DisableHomeAgentsDir
		}
	}
	builtins := opts.Builtins
	if builtins == nil {
		builtins = BuiltinAgentDefinitions
	}

	var attempts []string

	for _, rung := range []struct {
		source DefinitionSource
		dir    string
	}{
		{SourceProject, projectDir},
		{SourceUserHome, homeDir},
	} {
		if rung.dir == DisableHomeAgentsDir {
			attempts = append(attempts, string(rung.source)+" lookup disabled")
			continue
		}
		path := filepath.Join(rung.dir, agentType+".md")
		def, err := LoadAgentDefinition(rung.dir, agentType)
		if err == nil {
			attempts = append(attempts, fmt.Sprintf("%s %s (resolved)", rung.source, path))
			def.Source = rung.source
			def.SourcePath = path
			return def, attempts, nil
		}
		attempts = append(attempts, fmt.Sprintf("%s %s (%v)", rung.source, path, err))
	}

	if def, ok := builtins[agentType]; ok {
		attempts = append(attempts, fmt.Sprintf("built-in table (resolved entry %q)", agentType))
		clone := *def
		clone.Source = SourceBuiltin
		clone.SourcePath = ""
		return &clone, attempts, nil
	}
	attempts = append(attempts, fmt.Sprintf("built-in table (no entry for %q)", agentType))

	return nil, attempts, fmt.Errorf("harness: no agent definition for subagent_type %q on any rung", agentType)
}

// LoadAgentDefinition reads <agentsDir>/<agentType>.md's YAML frontmatter
// and parses its `tools:` line. Resolving this file is what makes the
// fence DERIVED from a structural fact rather than requested prose: the
// PreToolUse payload names subagent_type, and this is the one place that
// name becomes a tool allowlist.
func LoadAgentDefinition(agentsDir, agentType string) (*AgentDefinition, error) {
	if agentsDir == "" {
		agentsDir = DefaultAgentsDir
	}
	path := filepath.Join(agentsDir, agentType+".md")
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("harness: open agent definition %s: %w", path, err)
	}

	// Read once: fence provenance and event identity must describe one snapshot.
	sum := sha256.Sum256(content)
	def := &AgentDefinition{Type: agentType, Closure: ClosedAllowlist, PersonaHash: fmt.Sprintf("p_%x", sum[:8])}
	sc := bufio.NewScanner(bytes.NewReader(content))
	delimiters := 0
	inFrontmatter := false
	for sc.Scan() {
		trimmed := strings.TrimSpace(sc.Text())
		if trimmed == "---" {
			delimiters++
			if delimiters == 1 {
				inFrontmatter = true
				continue
			}
			if delimiters == 2 {
				break
			}
		}
		if !inFrontmatter {
			continue
		}
		if strings.HasPrefix(trimmed, "tools:") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "tools:"))
			if rest != "" {
				def.Restricted = true
				for _, t := range strings.Split(rest, ",") {
					t = normalizeToolEntry(t)
					if t != "" {
						def.Tools = append(def.Tools, t)
					}
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("harness: scan agent definition %s: %w", path, err)
	}
	return def, nil
}

// normalizeToolEntry accepts the inline forms this deliberately small
// frontmatter reader supports. A YAML parser treats *, [ and ] specially, so
// valid definitions often quote a wildcard or wrap an inline list; both must
// reach has() as the actual tool name rather than as punctuation.
func normalizeToolEntry(tool string) string {
	tool = strings.TrimSpace(tool)
	tool = strings.Trim(tool, "[]")
	tool = strings.TrimSpace(tool)
	tool = strings.Trim(tool, "\"'")
	return strings.TrimSpace(tool)
}

// mcpToolPrefix is the namespace Claude Code gives every MCP tool:
// mcp__<server>__<tool>. A permission or tools: entry may also name a whole
// server (mcp__<server>) or wildcard it (mcp__<server>__*); all three share
// this prefix, so one case-insensitive prefix test covers every MCP grant
// form the agent-definition format admits.
const mcpToolPrefix = "mcp__"

const fsTransmissionDisclosure = ". Read scope is the whole visible filesystem, and every byte read is transmitted to the provider."

func (d *AgentDefinition) mcpGrants() (names []string, reaches bool) {
	if len(d.Denied) > 0 {
		return nil, true
	}
	for _, t := range d.Tools {
		if len(t) >= len(mcpToolPrefix) && strings.EqualFold(t[:len(mcpToolPrefix)], mcpToolPrefix) {
			names = append(names, t)
		}
	}
	return names, len(names) > 0
}

func (d *AgentDefinition) has(tool string) bool {
	if len(d.Denied) > 0 {
		// Agent and Task name the same native delegation capability. The
		// documented payload uses Agent (package comment), but a deny of
		// either spelling must prevent a false delegation grant.
		if isDelegationTool(tool) {
			for _, t := range d.Denied {
				if isDelegationTool(t) {
					return false
				}
			}
			return true
		}
		for _, t := range d.Denied {
			if strings.EqualFold(t, tool) {
				return false
			}
		}
		return true
	}
	for _, t := range d.Tools {
		if t == "*" {
			return true
		}
		if strings.EqualFold(t, tool) {
			return true
		}
	}
	return false
}

func isDelegationTool(tool string) bool {
	return strings.EqualFold(tool, "Agent") || strings.EqualFold(tool, "Task")
}

func (d *AgentDefinition) hasWildcard() bool {
	if len(d.Denied) > 0 {
		return false
	}
	for _, tool := range d.Tools {
		if tool == "*" {
			return true
		}
	}
	return false
}

func (d *AgentDefinition) provenance() string {
	switch d.Source {
	case SourceProject:
		return fmt.Sprintf(" [source: project agent definition %s — file-derived]", d.SourcePath)
	case SourceUserHome:
		return fmt.Sprintf(" [source: user-global agent definition %s — file-derived]", d.SourcePath)
	case SourceBuiltin:
		return " [source: built-in agent-type table — DOCUMENTATION-DERIVED, not file-derived; a Claude Code release can change this type's toolset with no local file changing, so no limit derived from it is claimed enforced]"
	default:
		return " [source: unrecorded]"
	}
}

// DeriveCeiling turns an agent definition's tool allowlist into a fence
// Ceiling. Two slats are the PROBE-VERIFIED facts: no Bash gives
// services:deny enforced; no Write/Edit/NotebookEdit gives fs:readonly
// enforced. A delegation tool conservatively widens both slats: it can launch
// a child with Bash and, unlike Bash's measured fs result, with a write tool.
// The other three slats (ledger, net, secrets) are this package's OWN
// EXTENSION of that same reasoning — everything that touches them (an
// issue-tracker CLI, curl/WebFetch) is itself gated by Bash, delegation,
// or a specific tool name, so their absence is equally structural. That
// extension was not independently probed and must not be cited with the
// same evidentiary weight as the two measured slats — each SlatProfile's
// Detail says which case it is.
//
// PROVENANCE AND CLOSURE DOWNGRADES: every Detail this returns carries the
// rung that produced the definition. A definition from SourceBuiltin and an
// OpenDenylist definition both downgrade every `enforced` claim to `honor`.
// The fence vocabulary defines `enforced` as "the driver has a structural
// mechanism that makes violation impossible"; documentation and an open tool
// namespace are not that mechanism. The modes still narrow (an Explore launch
// reports fs:readonly rather than fs:live), so the derived ceiling remains
// useful — it just cannot overstate its enforcement.
//
// MCP DOWNGRADE: the per-slat derivation below reads only
// first-party tool names (Bash, Agent, Task, Write, Edit, NotebookEdit,
// WebFetch, WebSearch). An MCP tool (mcp__<server>__<tool>) is arbitrary server code —
// local or provider-hosted — that can write files, open sockets, reach the
// ledger, or start services without being any of those names. So a
// definition that grants any MCP tool downgrades every `enforced` claim to
// `honor`, naming the MCP tool(s) in the Detail. Same argument as the
// open-denylist seam: a tools: allowlist that admits the mcp__ namespace is
// not a closed roster of KNOWN capabilities, because this package cannot see
// what an MCP tool does.
func DeriveCeiling(def *AgentDefinition) fence.Ceiling {
	if def.Closure == "" {
		panic("harness: AgentDefinition.Closure is required")
	}
	if def.Closure != ClosedAllowlist && def.Closure != ObservedRoster && def.Closure != OpenDenylist {
		panic(fmt.Sprintf("harness: unknown AgentDefinition.Closure %q", def.Closure))
	}

	ceil := deriveCeilingSlats(def)
	builtin := def.Source == SourceBuiltin
	openDenylist := def.Closure == OpenDenylist
	mcpNames, mcpReach := def.mcpGrants()
	mcpClause := ""
	if mcpReach {
		if len(mcpNames) > 0 {
			mcpClause = "grants MCP tool(s) " + strings.Join(mcpNames, ", ")
		} else {
			mcpClause = "its subtractive form admits every mcp__ tool not named"
		}
	}
	for _, slat := range fence.AllSlats {
		profile, ok := ceil[slat]
		if !ok {
			continue
		}
		detail := ""
		if profile.Detail != nil {
			detail = *profile.Detail
		}
		if builtin && profile.Enforcement == fence.Enforced {
			profile.Enforcement = fence.Honor
			profile.HonorReason = fence.ReasonUnbuilt
			detail += " — downgraded to not enforced: derived from the built-in table, which is documentation, not a file this repo reads"
		}
		if openDenylist {
			if profile.Enforcement == fence.Enforced {
				profile.Enforcement = fence.Honor
				profile.HonorReason = fence.ReasonUnbuilt
				detail += " — downgraded to not enforced: an open denylist is not a closed tool roster"
			} else {
				detail += " — also not a closed tool roster: this definition uses an open denylist"
			}
		}
		if mcpReach {
			// ReasonUnbuilt, not Unset/Unmeasured: the harness has no
			// mechanism that inspects or confines what an MCP server
			// does — there is no wired lever to measure (so not
			// Unmeasured) and no harness-side knob left unpulled (so not
			// Unset); the only lever, omitting the tool, is the
			// definition author's choice and was not taken. It also
			// matches the rule that every harness honor cell is
			// ReasonUnbuilt (TestHarnessCeiling_HonorReasonClasses).
			if profile.Enforcement == fence.Enforced {
				profile.Enforcement = fence.Honor
				profile.HonorReason = fence.ReasonUnbuilt
				detail += " — downgraded to not enforced: the agent definition " + mcpClause +
					"; an MCP tool can breach this limit under a name this derivation does not recognise"
			} else {
				detail += " — also " + mcpClause + "; an MCP tool can breach this limit under a name this derivation does not recognise"
			}
		}
		profile.Detail = fence.Detail(detail + def.provenance())
		ceil[slat] = profile
	}
	return ceil
}

func deriveCeilingSlats(def *AgentDefinition) fence.Ceiling {
	if !def.Restricted {
		return honorCeiling("no tools: allowlist on this agent definition — full toolset inherited, nothing structural to enforce")
	}

	hasBash := def.has("Bash")
	// The documented PreToolUse payload calls the native tool Agent, not
	// Task (package comment). Check both: either spelling delegates to a
	// child whose own roster can grant Bash and every capability Bash reaches.
	hasDelegation := def.has("Agent") || def.has("Task")
	hasWildcard := def.hasWildcard()
	hasShellReach := hasBash || hasDelegation
	hasWrite := def.has("Write") || def.has("Edit") || def.has("NotebookEdit") || hasDelegation
	hasNet := hasShellReach || def.has("WebFetch") || def.has("WebSearch")

	ceil := fence.Ceiling{}

	if hasWrite {
		fsDetail := "tools: allowlist grants Write/Edit/NotebookEdit — cannot structurally confine to a narrower fs mode"
		if hasDelegation {
			if hasWildcard {
				fsDetail = "tools: allowlist grants wildcard *, including Agent and Task, which can launch a subagent with Write/Edit/NotebookEdit — cannot structurally confine to a narrower fs mode"
			} else {
				fsDetail = "tools: allowlist grants Agent or Task, which can launch a subagent with Write/Edit/NotebookEdit — cannot structurally confine to a narrower fs mode"
			}
		}
		ceil[fence.SlatFS] = fence.SlatProfile{Mode: "live", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt,
			Detail: fence.Detail(fsDetail + fsTransmissionDisclosure)}
	} else {
		ceil[fence.SlatFS] = fence.SlatProfile{Mode: "readonly", Enforcement: fence.Enforced,
			Detail: fence.Detail("tools: allowlist has no Write/Edit/NotebookEdit, Agent, or Task — direct tool absence sample-ref0109 probe-verified; delegation exclusion is a conservative derivation" + fsTransmissionDisclosure)}
	}

	if hasShellReach {
		servicesDetail := "tools: allowlist grants Bash"
		if hasDelegation {
			if hasWildcard {
				servicesDetail = "tools: allowlist grants wildcard *, including Agent and Task, which can launch a subagent with Bash"
			} else {
				servicesDetail = "tools: allowlist grants Agent or Task, which can launch a subagent with Bash"
			}
		}
		ceil[fence.SlatServices] = fence.SlatProfile{Mode: "allow", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt,
			Detail: fence.Detail(servicesDetail)}
	} else {
		ceil[fence.SlatServices] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced,
			Detail: fence.Detail("tools: allowlist has no Bash — sample-ref0109 probe-verified")}
	}

	if hasNet {
		netDetail := "tools: allowlist grants Bash, WebFetch, or WebSearch"
		if hasDelegation {
			if hasWildcard {
				netDetail = "tools: allowlist grants wildcard *, including Agent and Task, which can launch a subagent with Bash or network-capable tools"
			} else {
				netDetail = "tools: allowlist grants Agent or Task, which can launch a subagent with Bash or network-capable tools"
			}
		}
		ceil[fence.SlatNet] = fence.SlatProfile{Mode: "allow", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt,
			Detail: fence.Detail(netDetail)}
	} else {
		ceil[fence.SlatNet] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced,
			Detail: fence.Detail("tools: allowlist has no Bash, WebFetch, or WebSearch — extension of the app probe, not independently measured")}
	}

	if hasShellReach {
		ledgerDetail := "tools: allowlist grants Bash, which can shell out to bd"
		if hasDelegation {
			if hasWildcard {
				ledgerDetail = "tools: allowlist grants wildcard *, including Agent and Task, which can launch a subagent with Bash that can shell out to bd"
			} else {
				ledgerDetail = "tools: allowlist grants Agent or Task, which can launch a subagent with Bash that can shell out to bd"
			}
		}
		ceil[fence.SlatLedger] = fence.SlatProfile{Mode: "write", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt,
			Detail: fence.Detail(ledgerDetail)}
	} else {
		ceil[fence.SlatLedger] = fence.SlatProfile{Mode: "none", Enforcement: fence.Enforced,
			Detail: fence.Detail("tools: allowlist has no Bash — extension of the app probe, not independently measured")}
	}

	ceil[fence.SlatSecrets] = fence.SlatProfile{Mode: "inherit", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt,
		Detail: fence.Detail("secrets exposure depends on settings.json deny rules, not the tools: allowlist — never claimed enforced by this package")}

	return ceil
}

func honorCeiling(detail string) fence.Ceiling {
	modes := map[fence.Slat]string{
		fence.SlatFS:       "live",
		fence.SlatLedger:   "write",
		fence.SlatNet:      "allow",
		fence.SlatServices: "allow",
		fence.SlatSecrets:  "inherit",
	}
	ceil := fence.HonorAll(modes, detail, fence.ReasonUnbuilt)
	fs := ceil[fence.SlatFS]
	fs.Detail = fence.Detail(detail + fsTransmissionDisclosure)
	ceil[fence.SlatFS] = fs
	return ceil
}
