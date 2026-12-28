package pluginpkg

import (
	"encoding/json"
	"fmt"
	"strings"
)

// HostInstaller is how a host REGISTERS a bridge that is already on disk.
//
// It exists to close a measured gap: peer-setup wrote a complete, valid
// bridge tree into <configdir>/plugins/peerrobots and both hosts reported
// zero plugins, because neither host loads a plugin from a directory
// nobody told it about. Writing the artifact and registering it are two
// different acts, and only the second one makes a host load anything.
//
// Every field is a MEASURED command, not a plausible one — same discipline
// as Surface. The commands here were run against claude-code 2.1.239 and
// codex-cli 0.146.0 on 2026-08-22, each one installing the shipped tree
// into a throwaway config dir and then confirming through the host's own
// `plugin list`.
//
// A host with no measured installer has NO HostInstaller rather than a
// guessed one. That absence is load-bearing: it is what lets apply say
// "staged, but this host was never asked to load it" instead of claiming
// an install it cannot substantiate.
type HostInstaller struct {
	// MarketplaceRootRel is the marketplace root the host's installer is
	// pointed at, relative to the installed bridge directory. "." when
	// the bridge directory IS the marketplace root.
	MarketplaceRootRel string

	// MarketplaceName is the name the marketplace manifest declares, and
	// therefore the name the host will know it by.
	MarketplaceName string

	// PluginName is the plugin's name inside that marketplace.
	PluginName string

	// PluginDirRel is where the plugin directory sits relative to the
	// marketplace root. It is a separate fact from MarketplaceRootRel
	// because the two hosts nest differently: Claude's marketplace lists
	// "./plugins/<name>", Codex's lists "./<name>".
	PluginDirRel string

	// NeedsEmittedMarketplace marks a host whose marketplace envelope
	// peer-setup must WRITE, because the plugin is emitted rather than
	// checked in. Codex's tree ships its own envelope; Claude's does not
	// exist until something writes it.
	NeedsEmittedMarketplace bool

	// MarketplaceAdd, Install, and List are argument vectors for Command
	// (from the matching Surface). Three placeholders are substituted:
	// MarketplaceRootPlaceholder, PluginIDPlaceholder, and
	// MarketplaceNamePlaceholder.
	MarketplaceAdd []string
	Install        []string
	List           []string

	// Uninstall and MarketplaceRemove reverse Install and MarketplaceAdd.
	// They exist because of a measured cost of their absence: uninstall
	// removed the bridge tree and left the host's own registry entry
	// behind, pointing at a marketplace root that no longer existed — the
	// registration defect running backwards.
	//
	// MEASURED 2026-08-23 against claude-code 2.1.241 and codex-cli
	// 0.149.0, each in a throwaway config dir (CLAUDE_CONFIG_DIR /
	// CODEX_HOME) that peer-setup had really applied into. Three findings
	// are load-bearing on how a caller must use them:
	//
	//  1. EXIT STATUS IS NOT EVIDENCE, IN EITHER DIRECTION. Against an
	//     already-absent plugin, `claude plugin uninstall` and both hosts'
	//     `plugin marketplace remove` exit 1 with a "not found" message —
	//     a correct no-op, not a failure. And `codex plugin remove` exits
	//     0 printing "Removed plugin `peer` from marketplace `peerrobots`"
	//     for a plugin it does not have. So a caller must CONFIRM through
	//     List and report what the host said, exactly as apply does.
	//
	//  2. UN-REGISTER BEFORE REMOVING THE TREE. `codex plugin list --json`
	//     FAILS OUTRIGHT while a configured marketplace's root is missing
	//     ("failed to load configured marketplace snapshot(s)"), which is
	//     precisely the state removing the tree first creates: the
	//     confirming question can no longer be asked. Both hosts' removal
	//     verbs still succeed with the root already gone, so that state is
	//     recoverable — but it is not a state to walk into on purpose.
	//
	//  3. UNINSTALL IS PLUGIN-SCOPED. `plugin uninstall` / `plugin remove`
	//     leaves the marketplace registered on both hosts (measured via
	//     `plugin marketplace list`), so reversing MarketplaceAdd needs
	//     its own verb rather than riding along.
	//
	// A host with no measured un-registration leaves these empty, and
	// uninstall says so rather than inventing one — same rule as the
	// installer half.
	Uninstall         []string
	MarketplaceRemove []string

	// ListFormat names the shape List's output takes, because the two
	// hosts genuinely disagree and neither is wrong. See ParseInstalled.
	ListFormat string
}

// Placeholders substituted into a HostInstaller's argument vectors. They
// are explicit tokens rather than positional indexes so a reader of the
// table can see what each argument is without counting.
const (
	MarketplaceRootPlaceholder = "{{marketplace-root}}"
	PluginIDPlaceholder        = "{{plugin-id}}"
	// MarketplaceNamePlaceholder is the marketplace's own name, which the
	// removal verbs take instead of a path: a marketplace is de-registered
	// by the name it was registered UNDER, and by then its path may well
	// be gone.
	MarketplaceNamePlaceholder = "{{marketplace-name}}"
)

// List output shapes, measured.
const (
	// ListFormatClaudeArray — `claude plugin list --json` prints a JSON
	// ARRAY of objects with "id" and "enabled".
	ListFormatClaudeArray = "claude-array"

	// ListFormatCodexObject — `codex plugin list --json` prints an OBJECT
	// with "installed"/"available" arrays whose entries carry "pluginId",
	// "installed", and "enabled".
	ListFormatCodexObject = "codex-object"
)

// PluginID is the identifier the host knows this bridge by.
func (h HostInstaller) PluginID() string {
	return h.PluginName + "@" + h.MarketplaceName
}

// Args substitutes the placeholders in one argument vector.
func (h HostInstaller) Args(template []string, marketplaceRoot string) []string {
	out := make([]string, 0, len(template))
	for _, a := range template {
		a = strings.ReplaceAll(a, MarketplaceRootPlaceholder, marketplaceRoot)
		a = strings.ReplaceAll(a, PluginIDPlaceholder, h.PluginID())
		a = strings.ReplaceAll(a, MarketplaceNamePlaceholder, h.MarketplaceName)
		out = append(out, a)
	}
	return out
}

// Registration is what a host's own installer says about a plugin. It is
// deliberately NOT a bool: "the host says it is installed but disabled"
// and "the host has never heard of it" call for different operator
// actions, and a plain boolean cannot tell the difference between what
// the filesystem showed and what the host knew.
type Registration string

const (
	// RegistrationEnabled — the host reports the plugin installed AND
	// enabled. The only value that means the host will load it.
	RegistrationEnabled Registration = "enabled"

	// RegistrationDisabled — the host knows it and will not load it.
	RegistrationDisabled Registration = "disabled"

	// RegistrationAbsent — the host's installer answered, and does not
	// have this plugin: a complete tree on disk and a host that has never
	// been told about it.
	RegistrationAbsent Registration = "absent"

	// RegistrationUnknown — nobody asked, the host did not answer, or the
	// host has no measured installer. Never readable as "fine".
	RegistrationUnknown Registration = "unknown"
)

// ParseInstalled reads one host's `plugin list --json` output and reports
// what it says about pluginID.
//
// It returns RegistrationUnknown together with an error when the output
// cannot be parsed at all, so a caller can distinguish "the host says no"
// from "we could not tell" — the same distinction State draws, for the
// same reason.
func ParseInstalled(format string, out []byte, pluginID string) (Registration, error) {
	switch format {
	case ListFormatClaudeArray:
		var rows []struct {
			ID      string `json:"id"`
			Enabled *bool  `json:"enabled"`
		}
		if err := json.Unmarshal(trimToJSON(out), &rows); err != nil {
			return RegistrationUnknown, fmt.Errorf("pluginpkg: parsing claude plugin list: %w", err)
		}
		for _, r := range rows {
			if r.ID != pluginID {
				continue
			}
			if r.Enabled == nil {
				return RegistrationUnknown, nil
			}
			if *r.Enabled {
				return RegistrationEnabled, nil
			}
			return RegistrationDisabled, nil
		}
		return RegistrationAbsent, nil

	case ListFormatCodexObject:
		var doc struct {
			Installed []struct {
				PluginID  string `json:"pluginId"`
				Installed *bool  `json:"installed"`
				Enabled   *bool  `json:"enabled"`
			} `json:"installed"`
		}
		if err := json.Unmarshal(trimToJSON(out), &doc); err != nil {
			return RegistrationUnknown, fmt.Errorf("pluginpkg: parsing codex plugin list: %w", err)
		}
		for _, r := range doc.Installed {
			if r.PluginID != pluginID {
				continue
			}
			if r.Installed == nil || r.Enabled == nil {
				return RegistrationUnknown, nil
			}
			if !*r.Installed {
				return RegistrationAbsent, nil
			}
			if *r.Enabled {
				return RegistrationEnabled, nil
			}
			return RegistrationDisabled, nil
		}
		return RegistrationAbsent, nil
	}
	return RegistrationUnknown, fmt.Errorf("pluginpkg: unknown plugin list format %q", format)
}

func trimToJSON(out []byte) []byte {
	for i, b := range out {
		if b == '[' || b == '{' {
			return out[i:]
		}
	}
	return out
}

// Installers is the host-registration table, keyed exactly like Surfaces.
//
// agy is absent on purpose and its absence is the honest answer: no agy
// install verb has ever been run, for want of a second host to measure
// against, so there is no measured command to put here. Guessing one
// would let apply claim a registration nobody has ever seen succeed.
var Installers = map[string]HostInstaller{
	"claude": {
		MarketplaceRootRel:      ".",
		MarketplaceName:         "peerrobots",
		PluginName:              "peer",
		PluginDirRel:            "plugins/peer",
		NeedsEmittedMarketplace: true,
		MarketplaceAdd:          []string{"plugin", "marketplace", "add", MarketplaceRootPlaceholder, "--scope", "user"},
		Install:                 []string{"plugin", "install", PluginIDPlaceholder, "--scope", "user"},
		List:                    []string{"plugin", "list", "--json"},
		ListFormat:              ListFormatClaudeArray,
		// --scope user mirrors Install's scope: claude's uninstall
		// defaults to user, but stating it keeps the two symmetrical, so
		// a scope change on one side cannot silently un-pair them.
		Uninstall:         []string{"plugin", "uninstall", PluginIDPlaceholder, "--scope", "user"},
		MarketplaceRemove: []string{"plugin", "marketplace", "remove", MarketplaceNamePlaceholder},
	},
	"codex": {
		MarketplaceRootRel: "marketplace",
		MarketplaceName:    "peerrobots",
		PluginName:         "peer",
		PluginDirRel:       "peer",
		MarketplaceAdd:     []string{"plugin", "marketplace", "add", MarketplaceRootPlaceholder},
		Install:            []string{"plugin", "add", PluginIDPlaceholder},
		List:               []string{"plugin", "list", "--json"},
		ListFormat:         ListFormatCodexObject,
		Uninstall:          []string{"plugin", "remove", PluginIDPlaceholder},
		MarketplaceRemove:  []string{"plugin", "marketplace", "remove", MarketplaceNamePlaceholder},
	},
}
