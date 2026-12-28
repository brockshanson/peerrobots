package setup

import (
	"fmt"
	"sort"
	"strings"
)

// Capability is one thing a plan can install or confirm. Capabilities are
// what an operator edits; presets are only a convenient starting selection
// of them — editable presets, not permanent personas.
type Capability string

const (
	// CapRuntime is the peer binary itself, resolvable on PATH.
	CapRuntime Capability = "runtime"

	// CapMCP is the peer MCP server registration, which is host-neutral:
	// supported bridges supply host-specific registration; standalone setup
	// supplies an explicit manual stanza.
	CapMCP Capability = "mcp"

	// CapBridgeClaude, CapBridgeCodex, CapBridgeAgy are the per-host
	// bridges. They are separate capabilities rather than one "bridges"
	// capability because the acceptance criteria require Claude and Codex
	// bridge capabilities to be detected INDEPENDENTLY — one host being
	// absent must never mask another's state.
	CapBridgeClaude Capability = "bridge.claude"
	CapBridgeCodex  Capability = "bridge.codex"
	CapBridgeAgy    Capability = "bridge.agy"
)

func bridgeCapabilityForHost(hostID string) Capability {
	return Capability("bridge." + hostID)
}

func hostIDForBridgeCapability(c Capability) string {
	const prefix = "bridge."
	if !strings.HasPrefix(string(c), prefix) {
		return ""
	}
	return strings.TrimPrefix(string(c), prefix)
}

// Preset is a named starting selection of capabilities.
type Preset string

const (
	PresetStandalone Preset = "standalone"
	PresetClaude     Preset = "claude"
	PresetCodex      Preset = "codex"
	PresetAllHosts   Preset = "all-hosts"
)

var presetCapabilities = map[Preset][]Capability{
	PresetStandalone: {CapRuntime, CapMCP},
	PresetClaude:     {CapRuntime, CapMCP, CapBridgeClaude},
	PresetCodex:      {CapRuntime, CapMCP, CapBridgeCodex},
	PresetAllHosts:   {CapRuntime, CapMCP},
}

// KnownPresets returns the preset names in a stable order.
func KnownPresets() []Preset {
	return []Preset{PresetStandalone, PresetClaude, PresetCodex, PresetAllHosts}
}

// ParsePreset validates a preset name from the command line.
func ParsePreset(s string) (Preset, error) {
	for _, p := range KnownPresets() {
		if string(p) == s {
			return p, nil
		}
	}
	names := make([]string, 0, len(KnownPresets()))
	for _, p := range KnownPresets() {
		names = append(names, string(p))
	}
	return "", fmt.Errorf("setup: unknown preset %q (known: %s)", s, strings.Join(names, ", "))
}

// CapabilitiesFor resolves a preset against a detection pass. Only all-hosts
// depends on the detection — every other preset is a constant set, and
// resolving them against detection would make "what did I ask for" and
// "what is installed" the same field, which is the drift the spec's
// configuration rules forbid ("Store operator preferences, not facts that
// can drift. ... `installed: true` is not").
func CapabilitiesFor(p Preset, d Detection) []Capability {
	caps := append([]Capability(nil), presetCapabilities[p]...)
	if p == PresetAllHosts {
		for _, h := range d.Hosts {
			if h.State == StatePresent {
				caps = append(caps, bridgeCapabilityForHost(h.ID))
			}
		}
	}
	sort.Slice(caps, func(i, j int) bool { return caps[i] < caps[j] })
	return caps
}

// Recommend returns the SMALLEST preset that satisfies the observed
// environment, which is what the spec asks for ("Detection should
// recommend the smallest preset that satisfies the observed
// environment") — not the largest one that would fit.
//
// The rule, stated plainly so a surprising recommendation can be argued
// with rather than reverse-engineered:
//
//   - two or more host CLIs present → all-hosts, because any single-host
//     preset would silently leave one of them unbridged;
//   - exactly one → that host's preset, when one exists;
//   - none → standalone.
//
// A host that is present but has no preset of its own (agy today) does not
// promote a single-host machine to all-hosts: a all-hosts preset on a one-host
// machine buys nothing and asks the operator to review more than they
// need. It is reported in the reason instead.
func Recommend(d Detection) (Preset, string) {
	var present []string
	for _, h := range d.Hosts {
		if h.State == StatePresent {
			present = append(present, h.ID)
		}
	}
	sort.Strings(present)

	switch len(present) {
	case 0:
		return PresetStandalone, "no host CLI was found on PATH; peer runs standalone here"
	case 1:
		if p, ok := presetForHost(present[0]); ok {
			return p, fmt.Sprintf("%s is the only host CLI present", present[0])
		}
		return PresetStandalone, fmt.Sprintf("%s is the only host CLI present and has no preset of its own; select bridge.%s explicitly to install it", present[0], present[0])
	default:
		return PresetAllHosts, fmt.Sprintf("%d host CLIs are present (%s); a single-host preset would leave the others unbridged", len(present), strings.Join(present, ", "))
	}
}

func presetForHost(hostID string) (Preset, bool) {
	switch hostID {
	case "claude":
		return PresetClaude, true
	case "codex":
		return PresetCodex, true
	}
	return "", false
}
