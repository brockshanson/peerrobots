// Package bridge holds the Go side of the host-neutral bridge contract:
// the five intents,
// the structural read/engage/ledger effect taxonomy, the capability
// document a bridge publishes, the canonical engagement receipt and inline
// result, the admission boundary receipts cross before entering a parent
// context, and the equivalence comparator the contract's fixtures run
// through. The normative artifacts are the JSON schemas under schemas/
// (bridge-capability.v1.json, bridge-intent.v1.json, inline-result.v1.json,
// engagement-receipt.v1.json); this package mirrors their cross-field rules
// the way internal/peer/envelope mirrors envelope.v1.json — a Go consumer
// should not need an AJV run to catch a contradiction before it hits disk.
package bridge

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
)

// ContractVersion is the bridge-contract version this runtime implements.
// Negotiation is on MAJOR equality: a runtime MUST
// refuse a MAJOR-mismatched bridge explicitly rather than best-effort.
const ContractVersion = "1.0.0"

// CapabilityDocumentPath is the well-known location of a bridge's
// capability document, relative to THE INSTALLED BRIDGE'S OWN ROOT — the
// canonical copy peer-setup writes at install and the runtime re-verifies
// at load.
//
// Paths are bridge-root-relative, not workspace-relative.
// The document describes what THIS INSTALLATION offers — its host, its
// contract version, its tool surface — so a per-workspace copy would make
// "is a bridge installed?" answer differently depending on the directory
// you asked from, would multiply stale copies one per project, and could
// not be answered at all on a clean machine before any project is opened.
// There is exactly one canonical location and it means exactly one thing.
// A transport with a richer native handshake MAY additionally carry the
// document inline (§4); that is a copy in flight, never a second original.
const CapabilityDocumentPath = ".peerrobots/bridge-capability.json"

// CapabilityDocVersion is the capability-document schema version this
// runtime writes and understands (schemas/bridge-capability.v1.json's
// bridge_capability_version). It is distinct from ContractVersion: the
// document's own shape can rev without the contract's semantics moving.
const CapabilityDocVersion = "1.1.0"

// Intent is one of the five universal intents.
type Intent string

const (
	IntentConsult  Intent = "consult"
	IntentDelegate Intent = "delegate"
	IntentObserve  Intent = "observe"
	IntentSteer    Intent = "steer"
	IntentHarvest  Intent = "harvest"
)

// Effect is the structural mutation class a host applies its sandbox,
// approval, and exfiltration rules from. It names
// the verb-gating reality that already exists in cmd/peer/main.go — hire is
// gated by hireLedgerGate because it alone reaches the beads ledger;
// promote/nudge are deliberately ungated because they never exec bd — rather
// than inventing a parallel taxonomy.
//
// The set is extensible by contract MINOR rev, and a host encountering an
// unknown Effect MUST refuse that tool rather than guess a sandbox rule
// (fail closed, §9) — that rule is what makes adding an effect additive.
type Effect string

const (
	// EffectRead: no durable write anywhere. Observe, harvest.
	EffectRead Effect = "read"
	// EffectEngage: writes Peer-internal engagement records — registry
	// rows, envelopes, event log — but never the beads ledger and never
	// the workspace. Consult, steer.
	EffectEngage Effect = "engage"
	// EffectLedger: everything engage does, plus the shared beads ledger
	// and worktree custody. Delegate only.
	EffectLedger Effect = "ledger"
)

// EffectForIntent is the contract's fixed intent→effect pairing. A bridge
// may narrow its tool surface but may never relabel an effect; the
// capability schema enforces the same pairing with allOf conditionals.
var EffectForIntent = map[Intent]Effect{
	IntentConsult:  EffectEngage,
	IntentDelegate: EffectLedger,
	IntentObserve:  EffectRead,
	IntentSteer:    EffectEngage,
	IntentHarvest:  EffectRead,
}

var (
	semverPattern       = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	engagementIDPattern = regexp.MustCompile(`^eng_[0-9abcdefghjkmnpqrstvwxyz]{26}$`)
	namePattern         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	seatNamePattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	toolNamePattern     = regexp.MustCompile(`^peer_[a-z0-9_]{1,56}$`)
	errorCodePattern    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

// Host identifies the bridge/host that authored a document. Every field is
// HOST-AUTHORED and therefore untrusted: it must pass the admission
// boundary (boundary.go) before entering any parent context, and is never
// load-bearing for equivalence.
type Host struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Display string `json:"display,omitempty"`
}

// Capabilities is the spec's eight capability booleans. All eight are
// required in the schema so absence is never ambiguous with false.
type Capabilities struct {
	ImplicitSkillActivation bool `json:"implicit_skill_activation"`
	InlineResult            bool `json:"inline_result"`
	BackgroundActivity      bool `json:"background_activity"`
	ThreadInspection        bool `json:"thread_inspection"`
	InteractiveSteering     bool `json:"interactive_steering"`
	MCP                     bool `json:"mcp"`
	Hooks                   bool `json:"hooks"`
	PackagedDistribution    bool `json:"packaged_distribution"`
}

// Tool is one entry in a bridge's declared tool surface.
type Tool struct {
	Name        string `json:"name"`
	Intent      Intent `json:"intent"`
	Effect      Effect `json:"effect"`
	NativeAlias string `json:"native_alias,omitempty"`
}

// CapabilityDoc is what one bridge declares about itself
// (schemas/bridge-capability.v1.json).
type CapabilityDoc struct {
	BridgeCapabilityVersion string       `json:"bridge_capability_version"`
	BridgeContractVersion   string       `json:"bridge_contract_version"`
	Host                    Host         `json:"host"`
	Capabilities            Capabilities `json:"capabilities"`
	// Seats is optional and informational (G5): seat validation stays a
	// runtime check — an unknown seat fails with seat_unknown regardless
	// of what was declared here.
	Seats []string `json:"seats,omitempty"`
	Tools []Tool   `json:"tools"`
	// PayloadDigest names the bridge payload this installation was made
	// from: "sha256:<hex>" over the installed plugin tree, excluding this
	// document. peer-setup stamps it at install and compares it against
	// what its own build would install. The contract
	// version alone cannot say "the files changed" — v0.35.0 shipped new
	// command text under the same contract 1.0.0, and every receipt called
	// the v0.34.0 copy current. Absent on documents written before this field existed,
	// which detection reads as drift so they get replaced once.
	PayloadDigest string `json:"payload_digest,omitempty"`
}

// Validate does the cross-field checks the capability schema's allOf
// enforces: version shapes, open seat-name syntax, at least one tool, tool names in the reserved
// namespace, and the fixed intent→effect pairing (a bridge may narrow the
// surface, never relabel an effect).
func (d *CapabilityDoc) Validate() error {
	if !semverPattern.MatchString(d.BridgeCapabilityVersion) {
		return fmt.Errorf("bridge: capability document version %q is not semver", d.BridgeCapabilityVersion)
	}
	if !semverPattern.MatchString(d.BridgeContractVersion) {
		return fmt.Errorf("bridge: contract version %q is not semver", d.BridgeContractVersion)
	}
	if d.PayloadDigest != "" {
		digest, ok := strings.CutPrefix(d.PayloadDigest, "sha256:")
		if !ok || !hashutil.ValidSHA256Hex(digest) {
			return fmt.Errorf("bridge: payload_digest %q is not sha256:<64 hex>", d.PayloadDigest)
		}
	}
	seenSeats := make(map[string]struct{}, len(d.Seats))
	for _, seat := range d.Seats {
		if !seatNamePattern.MatchString(seat) {
			return fmt.Errorf("bridge: seat %q is not a conservative seat name", seat)
		}
		if _, exists := seenSeats[seat]; exists {
			return fmt.Errorf("bridge: seat %q is declared more than once", seat)
		}
		seenSeats[seat] = struct{}{}
	}
	if len(d.Tools) == 0 {
		return fmt.Errorf("bridge: capability document declares no tools")
	}
	for _, t := range d.Tools {
		if !toolNamePattern.MatchString(t.Name) {
			return fmt.Errorf("bridge: tool name %q is outside the reserved peer_* namespace", t.Name)
		}
		want, known := EffectForIntent[t.Intent]
		if !known {
			return fmt.Errorf("bridge: tool %q declares unknown intent %q", t.Name, t.Intent)
		}
		if t.Effect != want {
			return fmt.Errorf("bridge: tool %q relabels intent %q as effect %q (contract says %q) — narrowing is allowed, relabeling is not", t.Name, t.Intent, t.Effect, want)
		}
	}
	return nil
}

// MeetsFloor reports whether the document clears the minimum viable
// capability set: a consult tool plus
// inline_result. peer-setup treats a document below this floor as a FAILED
// install, not a degraded one — the honest-but-useless bridge that declares
// everything false degrades explicitly and does nothing.
func (d *CapabilityDoc) MeetsFloor() bool {
	if !d.Capabilities.InlineResult {
		return false
	}
	for _, t := range d.Tools {
		if t.Intent == IntentConsult {
			return true
		}
	}
	return false
}
