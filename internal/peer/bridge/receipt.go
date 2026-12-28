package bridge

import (
	"fmt"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// ReceiptVersion / InlineResultVersion are the schema versions this package
// authors (both invariant fields of their documents).
const (
	ReceiptVersion      = "1.3.0"
	InlineResultVersion = "1.1.0"
)

// Model is model identity as the receipt/inline result carry it: the
// envelope's discipline (requested / observed-or-null / verification), minus
// the envelope's internal `source` field, which does not cross the bridge.
type Model struct {
	Requested    string  `json:"requested"`
	Observed     *string `json:"observed"`
	Verification string  `json:"verification"`
}

func (m *Model) validate(where string) error {
	switch m.Verification {
	case "observed", "unverified", "mismatch":
	default:
		return fmt.Errorf("bridge: %s: verification %q outside the closed set", where, m.Verification)
	}
	if m.Observed != nil && m.Verification == "unverified" {
		return fmt.Errorf("bridge: %s: observed model recorded under verification=unverified — the exact defect the field split exists to prevent", where)
	}
	return nil
}

// Artifact is one thing an engagement left behind. SHA256 and Kind are the
// equivalence-bearing identity (custody survives host differences —
// the parity evidence); BlobPath is where THIS host stored the bytes.
type Artifact struct {
	SHA256   string `json:"sha256" equivalence:"invariant"`
	Kind     string `json:"kind" equivalence:"invariant"`
	BlobPath string `json:"blob_path,omitempty" equivalence:"host-variant"`
}

// Attachment is a path-free identity for caller-provided input bytes.
type Attachment struct {
	Name   string `json:"name,omitempty"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

var artifactKinds = map[string]bool{"response": true, "bundle": true, "tar": true, "log": true}

// Lineage is the session/run that created the engagement — per-host
// observations, all host-variant. The invariant parent bead id lives at the
// receipt's top level, not here (G2: no invariant field inside a
// host-variant container, because a container-level comparator walk would
// skip it).
type Lineage struct {
	SessionID string `json:"session_id,omitempty"`
	RunID     string `json:"run_id,omitempty"`
}

// Receipt is the durable engagement receipt
// (schemas/engagement-receipt.v1.json). The `equivalence` tag on every
// field is the contract's field classification (bridge-contract.md §6) —
// invariant / host-variant / host-authored — and it is load-bearing:
// EquivalentReceipts walks these tags, and a reflected test fails any field
// added without one. Classification is a decision, not a default.
type Receipt struct {
	ReceiptVersion string           `json:"receipt_version" equivalence:"invariant"`
	DelegationID   string           `json:"delegation_id,omitempty" equivalence:"invariant"`
	EngagementID   string           `json:"engagement_id" equivalence:"invariant"`
	BeadActor      string           `json:"bead_actor,omitempty" equivalence:"invariant"`
	Name           string           `json:"name" equivalence:"invariant"`
	Intent         Intent           `json:"intent" equivalence:"invariant"`
	Verb           string           `json:"verb" equivalence:"invariant"`
	Seat           string           `json:"seat" equivalence:"invariant"`
	Status         envelope.Status  `json:"status" equivalence:"invariant"`
	TerminalReason string           `json:"terminal_reason,omitempty" equivalence:"invariant"`
	BeadID         string           `json:"bead_id,omitempty" equivalence:"invariant"`
	ParentBeadID   string           `json:"parent_bead_id,omitempty" equivalence:"invariant"`
	Artifacts      []Artifact       `json:"artifacts" equivalence:"invariant"`
	Source         *registry.Source `json:"source,omitempty" equivalence:"invariant"`
	Attachments    []Attachment     `json:"attachments,omitempty" equivalence:"invariant"`
	Model          Model            `json:"model" equivalence:"host-variant"`
	Usage          *envelope.Usage  `json:"usage,omitempty" equivalence:"host-variant"`
	StartedAt      string           `json:"started_at" equivalence:"host-variant"`
	EndedAt        string           `json:"ended_at" equivalence:"host-variant"`
	Lineage        Lineage          `json:"lineage,omitempty" equivalence:"host-variant"`
	Host           Host             `json:"host" equivalence:"host-authored"`
}

var receiptVerbs = map[string]bool{"ask": true, "council": true, "hire": true, "harness": true}

// Validate mirrors the schema's cross-field allOf rules so a Go author
// catches a contradiction before it hits disk: status is envelope's closed
// set; a non-success receipt carries a terminal_reason that is a validated
// error CODE (never prose — G8, the boundary.go allowlist ruling); a
// success receipt carries none; only delegate/harvest emit receipts in v1;
// artifact identities are well-formed.
func (r *Receipt) Validate() error {
	if !semverPattern.MatchString(r.ReceiptVersion) {
		return fmt.Errorf("bridge: receipt version %q is not semver", r.ReceiptVersion)
	}
	if r.DelegationID != "" && !idgen.ValidDelegationID(r.DelegationID) {
		return fmt.Errorf("bridge: receipt delegation_id %q is malformed", r.DelegationID)
	}
	if !engagementIDPattern.MatchString(r.EngagementID) {
		return fmt.Errorf("bridge: receipt engagement_id %q is malformed", r.EngagementID)
	}
	if !namePattern.MatchString(r.Name) {
		return fmt.Errorf("bridge: receipt name %q is malformed", r.Name)
	}
	switch r.Intent {
	case IntentDelegate, IntentHarvest:
	case IntentConsult, IntentObserve, IntentSteer:
		return fmt.Errorf("bridge: intent %q does not emit receipts in v1", r.Intent)
	default:
		return fmt.Errorf("bridge: receipt intent %q outside the closed set", r.Intent)
	}
	if !receiptVerbs[r.Verb] {
		return fmt.Errorf("bridge: receipt verb %q outside the closed set", r.Verb)
	}
	if r.Intent == IntentDelegate && r.Verb != "hire" && r.Verb != "council" {
		return fmt.Errorf("bridge: delegate receipt cannot carry verb %q", r.Verb)
	}
	switch r.Status {
	case envelope.StatusSuccess:
		if r.TerminalReason != "" {
			return fmt.Errorf("bridge: success receipt must not carry terminal_reason")
		}
	case envelope.StatusError, envelope.StatusRefused, "timeout", "truncated":
		if !errorCodePattern.MatchString(r.TerminalReason) {
			return fmt.Errorf("bridge: terminal_reason %q is not a validated error code token (prose never crosses — G8)", r.TerminalReason)
		}
	default:
		return fmt.Errorf("bridge: receipt status %q outside the closed set", r.Status)
	}
	for i, a := range r.Artifacts {
		if !hashutil.ValidSHA256Hex(a.SHA256) {
			return fmt.Errorf("bridge: artifact %d sha256 %q is malformed", i, a.SHA256)
		}
		if !artifactKinds[a.Kind] {
			return fmt.Errorf("bridge: artifact %d kind %q outside the closed set", i, a.Kind)
		}
	}
	if r.Source != nil {
		if err := r.Source.Validate(); err != nil {
			return fmt.Errorf("bridge: receipt source: %w", err)
		}
	}
	for i, a := range r.Attachments {
		if !hashutil.ValidSHA256Hex(a.SHA256) || a.Bytes < 0 || strings.ContainsAny(a.Name, `/\\`) {
			return fmt.Errorf("bridge: attachment %d is not a path-free sha256/bytes identity", i)
		}
	}
	if err := r.Model.validate("receipt model"); err != nil {
		return err
	}
	if err := validateUsage("receipt", r.Usage); err != nil {
		return err
	}
	return nil
}

func validateUsage(where string, usage *envelope.Usage) error {
	if usage == nil {
		return nil
	}
	if err := usage.ValidateBilling(); err != nil {
		return fmt.Errorf("bridge: %s %w", where, err)
	}

	if usage.Availability == envelope.UsageReported {
		switch {
		case usage.Input == nil && usage.Output == nil:
			return fmt.Errorf("bridge: %s usage: reported usage is missing input and output counts", where)
		case usage.Input == nil:
			return fmt.Errorf("bridge: %s usage: reported usage is missing input count", where)
		case usage.Output == nil:
			return fmt.Errorf("bridge: %s usage: reported usage is missing output count", where)
		}
		for _, counter := range usageCounters(usage) {
			if counter.value != nil && *counter.value < 0 {
				return fmt.Errorf("bridge: %s usage: reported usage %s count %d must not be negative", where, counter.name, *counter.value)
			}
		}
		return nil
	}

	// The schema's non-reported branch requires all counters to be explicitly
	// null. Go's non-omitempty fields serialize nil pointers as those nulls;
	// reject a contradictory count rather than quietly discarding it.
	switch usage.Availability {
	case envelope.UsageUnreported, envelope.UsageCaptureFailed:
		for _, counter := range usageCounters(usage) {
			if counter.value != nil {
				return fmt.Errorf("bridge: %s usage: %s usage requires %s to be null", where, usage.Availability, counter.name)
			}
		}
		return nil
	default:
		return fmt.Errorf("bridge: %s usage: availability %q outside the closed set", where, usage.Availability)
	}
}

type usageCounter struct {
	name  string
	value *int64
}

func usageCounters(u *envelope.Usage) []usageCounter {
	return []usageCounter{
		{"input", u.Input},
		{"output", u.Output},
		{"thinking", u.Thinking},
		{"cache_read", u.CacheRead},
		{"cache_write", u.CacheWrite},
		{"charged_micros", u.ChargedMicros},
		{"list_equivalent_micros", u.ListEquivalentMicros},
	}
}

// InlineResult is the canonical shape returned INTO a parent context
// (schemas/inline-result.v1.json). The existing peer_ask MCP tool's
// meta-line + diagnostics + body content blocks are a valid host projection
// of exactly this — which is why peer_ask maps to the contract with no wire
// change (bridge-contract.md §10).
type InlineResult struct {
	InlineResultVersion string          `json:"inline_result_version"`
	DelegationID        string          `json:"delegation_id,omitempty"`
	EngagementID        string          `json:"engagement_id"`
	Seat                string          `json:"seat"`
	Model               Model           `json:"model"`
	Usage               *envelope.Usage `json:"usage,omitempty"`
	Diagnostics         string          `json:"diagnostics,omitempty"`
	Body                string          `json:"body"`
}

// Validate mirrors the inline-result schema's constraints.
func (ir *InlineResult) Validate() error {
	if !semverPattern.MatchString(ir.InlineResultVersion) {
		return fmt.Errorf("bridge: inline result version %q is not semver", ir.InlineResultVersion)
	}
	if ir.DelegationID != "" && !idgen.ValidDelegationID(ir.DelegationID) {
		return fmt.Errorf("bridge: inline result delegation_id %q is malformed", ir.DelegationID)
	}
	if !engagementIDPattern.MatchString(ir.EngagementID) {
		return fmt.Errorf("bridge: inline result engagement_id %q is malformed", ir.EngagementID)
	}
	if ir.Seat == "" {
		return fmt.Errorf("bridge: inline result requires a seat")
	}
	if err := ir.Model.validate("inline result model"); err != nil {
		return err
	}
	return validateUsage("inline result", ir.Usage)
}
