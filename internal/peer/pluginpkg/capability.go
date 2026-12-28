package pluginpkg

import "github.com/peerrobots/peerrobots/internal/peer/bridge"

// CapabilityDecl is what one host's emitted bridge declares about itself in
// its capability document. It is the third table in this package's set of
// three, keyed exactly like Surfaces and Layouts, and it answers the
// question those two do not:
//
//	Surface — where does this host live on this machine?
//	Layout  — where do files live inside the emitted plugin?
//	Decl    — what does the emitted plugin claim to be able to do?
//
// The emitter authors the capability document at install time; the running
// bridge never writes it. The document must exist the instant `peer-setup
// apply` finishes — before any host has ever loaded the plugin — because
// that is what the round trip verify checks, and because peer-setup cannot
// validate a document that does not exist yet. At load, `peer-setup verify`
// re-verifies it (detect.go:134-154). A SessionStart hook cannot carry this
// warning instead: it only surfaces if a reader is watching the host's hook
// output at exactly the right moment, so a missing capability document would
// ship silently.
//
// Every boolean here is a claim about the shipped bridge, not about the
// host's theoretical maximum. Claude Code can run background activity; the
// bridge this package emits exposes no surface for it, so the declaration
// is false. Declaring a host's ceiling instead of the bridge's floor would
// make the document useless for exactly the negotiation it exists for —
// a consumer reads it to learn what it may call, not what the vendor's
// changelog mentions.
//
// A host with a Layout but no Decl is refused by Emit, the same discipline
// Layout.HookEvents enforces for an undeclared lifecycle event: an absent
// entry means nobody decided what this bridge claims, and a default that
// "helpfully" fills it in is how an untrue declaration ships.
type CapabilityDecl struct {
	// HostID is the CONTRACT-facing host identity written to host.id —
	// "claude-code", not this table's key "claude". The two differ on
	// purpose: the key is Peer's internal host selector (a `--preset`
	// value, a Layouts lookup), while host.id is what a document reader
	// on another machine sees, and the contract's own examples and the
	// checked-in Codex document already use the long form.
	HostID string

	// Display is the optional human-facing host name (host.display).
	Display string

	// Capabilities is the spec's eight booleans, all required.
	Capabilities bridge.Capabilities

	// Tools is the declared tool surface. A bridge may NARROW the
	// contract surface but may never relabel an effect — bridge.
	// CapabilityDoc.Validate enforces the intent→effect pairing, and Emit
	// runs it before writing, so a wrong entry here fails the emit rather
	// than shipping a document that lies about its own effects.
	Tools []bridge.Tool
}

// CapabilityDecls is the declaration table Emit consults, keyed like
// Layouts and Surfaces. Codex is absent because it is hand-maintained
// (HandMaintainedHosts): its document is the checked-in one under
// integrations/codex/, not one this emitter writes.
var CapabilityDecls = map[string]CapabilityDecl{
	"claude": {
		HostID:  "claude-code",
		Display: "Claude Code",
		Capabilities: bridge.Capabilities{
			ImplicitSkillActivation: false,
			InlineResult:            true,
			BackgroundActivity:      false,
			ThreadInspection:        false,
			InteractiveSteering:     false,
			MCP:                     true,
			Hooks:                   true,
			PackagedDistribution:    true,
		},
		Tools: claudeToolSurface,
	},
	"agy": {
		HostID:  "agy",
		Display: "Antigravity CLI (agy)",
		Capabilities: bridge.Capabilities{
			ImplicitSkillActivation: false,
			InlineResult:            true,
			BackgroundActivity:      false,
			ThreadInspection:        false,
			InteractiveSteering:     false,
			MCP:                     true,
			Hooks:                   false,
			PackagedDistribution:    true,
		},
		Tools: agyToolSurface,
	},
}

var claudeToolSurface = []bridge.Tool{
	{
		Name:        "peer_ask",
		Intent:      bridge.IntentConsult,
		Effect:      bridge.EffectEngage,
		NativeAlias: "/peer:ask",
	},
	{
		Name:        "peer_hire",
		Intent:      bridge.IntentDelegate,
		Effect:      bridge.EffectLedger,
		NativeAlias: "/peer:hire",
	},
	{
		Name:        "peer_status",
		Intent:      bridge.IntentObserve,
		Effect:      bridge.EffectRead,
		NativeAlias: "/peer:status",
	},
}

var agyToolSurface = []bridge.Tool{
	{Name: "peer_ask", Intent: bridge.IntentConsult, Effect: bridge.EffectEngage},
	{Name: "peer_hire", Intent: bridge.IntentDelegate, Effect: bridge.EffectLedger},
	{Name: "peer_status", Intent: bridge.IntentObserve, Effect: bridge.EffectRead},
}
