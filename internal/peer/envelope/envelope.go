// Package envelope implements the per-turn capture record
// (schemas/envelope.v1.json). Capture is an invariant of the driver, not a
// virtue of the caller: every driver, every tier, produces one of these on
// every turn, and the type makes it structurally impossible to record a
// requested value under an observed key.
package envelope

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/peerrobots/peerrobots/internal/peer/failpoint"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// Version is the envelope schema version this package writes. Independent
// of the event schema version: they change for different reasons.
//
// 2.0.0: MAJOR bump for the new required `fence_basis` field — a
// pre-2.0.0 envelope has no way to say whether its fence was actually
// applied or is a refusal-path stand-in, so this is a breaking shape change,
// not an additive one.
//
// 3.0.0: MAJOR bump, one migration carrying three changes — continuation
// gains a required, driver-asserted `scope` orthogonal to `kind`; four
// fence_basis/status/turn/unknown-mode cross-field conditionals; and an
// optional error.provider_handle debug field.
//
// 3.1.0: MINOR bump for the new optional, additive top-level `warnings`
// field. "Additive means no bump" is one-directional: a schema.v1.json
// with `unevaluatedProperties: false` PREDATING this change rejects any
// envelope that now carries `warnings`, and leaving envelope_version
// literally unchanged would give a consumer no way to tell which shape it
// holds. Repo precedent for exactly this case is a MINOR bump, not a
// no-op: schemas/lease.v1.json 1.0.0->1.1.0 (supervisor/lease.go
// LeaseSchemaVersion) and engagement.v1.json 3.1.0->3.2.0 (registry.go
// SchemaVersion) both bumped MINOR for an optional, additive,
// backward-compatible field exactly like this one. Every 3.0.0 envelope
// still validates unchanged against 3.1.0.
//
// 3.2.0: MINOR bump for the additive `cancelled` terminal status. Older
// consumers can still read every earlier envelope unchanged; the bump lets
// strict enum validators distinguish this explicit operator cancellation
// from a provider error.
//
// 4.0.0: MAJOR bump replacing usage.cost_micros, a single
// field that meant different things per seat (claude's figure is a
// provider-documented LIST-PRICE ESTIMATE, not a charge; codex/gemini left
// it null), with three fields that do not collapse that distinction:
// usage.billing (which billing model the call ran under, as OBSERVED, never
// assumed), usage.charged_micros (money actually charged — 0 only when a
// subscription was observed, null otherwise, NEVER derived from list
// price), and usage.list_equivalent_micros + usage.list_basis (what the
// usage would cost at list, independent of what was charged). A pre-4.0.0
// envelope's cost_micros reads forward as list_equivalent_micros with basis
// provider_reported, charged_micros null, billing.mode unknown — see
// Usage.UnmarshalJSON. Unknown is explicit everywhere in this shape; it is
// never represented by an absent field.
// 4.1.0: MINOR bump adding the optional provider_billed object for a
// provider-native billed unit that must not be collapsed into tokens or USD.
// 4.2.0: MINOR bump adding the optional worktree_capture_sha for the commit
// Peer created after a hire turn. It names delivery evidence, not provider
// response content.
// 4.3.0: MINOR bump adding the optional diff_empty, and widening
// worktree_capture_sha to the branch tip rather than only a freshly-created
// commit — both now set whenever capture ran at all.
// 4.4.0: MINOR bump adding the optional structured fence_downgrade record,
// so binary-identity drift is a durable machine fact rather than a warning
// string, the optional seat_sha256/seat_version/auth_source provenance
// fields and the redacted failure vendor log of non-successful turns.
// 4.5.0: MINOR bump adding the optional limit_check, for a job that peer's
// own check of the seat's limits stopped or moved to the kept copy.
const Version = "4.5.0"

// ContinuationScope is the re-entry capability a continuation handle has
// actually PROVEN, asserted by the driver that measured it — never derived
// from driver_tier: tier is an observation-channel label, not a capability
// statement.
type ContinuationScope string

const (
	// ScopeAnySession is re-enterable from any session: codex `exec
	// resume`, agy conversation resume, and the tier-1 claude
	// `claude --resume` handle are all live-verified on this basis.
	ScopeAnySession ContinuationScope = "any_session"
	// ScopeOwningSession is re-enterable only from the session that minted
	// it — a future harness handle whose scope has been proven, not yet
	// shipped (harness asserts ScopeNone until then).
	ScopeOwningSession ContinuationScope = "owning_session"
	// ScopeNone means no usable handle. Always paired with Kind "none".
	ScopeNone ContinuationScope = "none"
)

type Continuation struct {
	Kind  string            `json:"kind"` // thread | conversation | session | none — pure token-namespace as of 3.0.0, carries no capability claim
	ID    *string           `json:"id"`
	Scope ContinuationScope `json:"scope"` // any_session | owning_session | none — the capability claim; see ContinuationScope
}

// NoneContinuation is the representation of "no usable handle": a non-none
// kind never carries a null id, so this is the one value that means "not
// yet, or never, resumable." scope is always `none` alongside it (schema's
// kind:none <=> scope:none conditional).
func NoneContinuation() Continuation { return Continuation{Kind: "none", ID: nil, Scope: ScopeNone} }

type ModelVerification string

const (
	Observed   ModelVerification = "observed"
	Unverified ModelVerification = "unverified"
	Mismatch   ModelVerification = "mismatch"
)

type Model struct {
	Requested    string            `json:"requested"`
	Observed     *string           `json:"observed"`
	Verification ModelVerification `json:"verification"`
	Source       *string           `json:"source,omitempty"`
}

// UnverifiedModel is what a driver records when it cannot determine what
// ran: never fall back to the requested value under the observed key.
func UnverifiedModel(requested string) Model {
	return Model{Requested: requested, Observed: nil, Verification: Unverified}
}

type UsageAvailability string

const (
	UsageReported      UsageAvailability = "reported"
	UsageUnreported    UsageAvailability = "unreported"
	UsageCaptureFailed UsageAvailability = "capture_failed"
)

// BillingMode is which billing model a call ran under, as a driver
// OBSERVED it from a boundary signal — never assumed from a seat's typical
// auth posture, and never inferred from whether a cost figure happened to
// be present.
type BillingMode string

const (
	// BillingSubscription is a flat-rate plan (e.g. Claude Code under a
	// Claude subscription): the call cost nothing beyond the plan itself.
	BillingSubscription BillingMode = "subscription"
	// BillingMetered is pay-per-token API billing.
	BillingMetered BillingMode = "metered_api"
	// BillingCredits is a provider-native credit ledger rather than a token
	// price. Copilot reports its consumption in nano AI credits.
	BillingCredits BillingMode = "credits"
	// BillingUnknown is the honest default whenever no boundary signal
	// was available — never an absent field, and never a guess.
	BillingUnknown BillingMode = "unknown"
)

// BillingEvidence names which boundary signal BillingMode was read from.
type BillingEvidence string

const (
	// EvidenceInitAPIKeySource is claude's stream-json system/init
	// apiKeySource field: "none" means subscription; any key source
	// value means metered_api.
	EvidenceInitAPIKeySource BillingEvidence = "init_api_key_source"
	// EvidenceAuthStatus is claude's `auth status` authMethod field
	// (cmd/peer/doctor.go), a weaker, out-of-band fallback to the same
	// distinction init_api_key_source makes inline.
	EvidenceAuthStatus BillingEvidence = "auth_status"
	// EvidenceEnvAllowlist is a driver's own secrets allowlist reporting
	// whether an API-key-shaped environment variable reached the
	// subprocess.
	EvidenceEnvAllowlist BillingEvidence = "env_allowlist"
	// EvidenceUsageReport is Copilot's --usage-output-file JSON, or the
	// equivalent terminal usage checkpoint fallback.
	EvidenceUsageReport BillingEvidence = "usage_report"
	// EvidenceNone pairs with BillingUnknown: no boundary signal was
	// consulted, or none exists for this seat.
	EvidenceNone BillingEvidence = "none"
)

// Billing is the billing model one call ran under, plus the evidence for
// that claim — the answer to usage carrying one cost field
// that meant different things per seat. See Usage.ChargedMicros's doc
// comment for how this gates whether a charge can ever be recorded.
type Billing struct {
	Mode     BillingMode     `json:"mode"`
	Evidence BillingEvidence `json:"evidence"`
	// Observed is the raw signal string this was read from, e.g.
	// "apiKeySource=none". Empty when Evidence is EvidenceNone.
	Observed string `json:"observed"`
}

// UnknownBilling is the honest default: no boundary signal, mode unknown.
// A driver that has not been taught a seat's billing signal produces this,
// never a zero-value Billing{} with an empty Mode string — Usage's own
// MarshalJSON substitutes this for a zero-value Billing on every write
// path, so a caller that never sets the field still emits a valid one.
func UnknownBilling() Billing { return Billing{Mode: BillingUnknown, Evidence: EvidenceNone} }

// BasisProviderReported is the only ListBasis value a driver writes
// directly, at capture time: the provider itself supplied the figure
// (claude's total_cost_usd, which Anthropic documents as a list-price
// estimate — modelUsage.*.costBasis "list" — even under subscription
// auth). A read-time consumer that prices tokens against peer's own rate
// table (internal/peer/pricing) uses the distinct "pricebook@<id>" form
// instead; the two are never confused because one is written into the
// envelope and the other never is — see pricing.go's package doc.
const BasisProviderReported = "provider_reported"

// Usage is one turn's token counts and billing facts, normalized across
// providers from the provider's own usage object — never the blended
// human-mode figure, which excludes cached input and cannot support real
// pricing.
type Usage struct {
	Availability UsageAvailability `json:"availability"`
	Input        *int64            `json:"input"`
	Output       *int64            `json:"output"`
	Thinking     *int64            `json:"thinking"`
	CacheRead    *int64            `json:"cache_read"`
	CacheWrite   *int64            `json:"cache_write"`

	// ProviderBilled keeps a provider's native billed unit beside token diagnostics; nil means none was reported.
	ProviderBilled *ProviderBilled `json:"provider_billed"`

	// Billing is which billing model this call ran under, as observed.
	// Never the zero value on the wire — see UnknownBilling.
	Billing Billing `json:"billing"`

	// ChargedMicros is money actually charged, in USD micros. It is 0
	// ONLY when Billing.Mode is BillingSubscription and that mode was
	// OBSERVED (never assumed); it is null whenever the actual charge is
	// not known — which includes BillingMetered, where peer has a
	// list-price figure but no way to know whether a vendor discount or
	// committed-use rate applied. This field is NEVER derived from
	// ListEquivalentMicros: a list-price number is not a bill, and this
	// type exists specifically so the two are never collapsed into one
	// field again, replacing the removed cost_micros.
	ChargedMicros *int64 `json:"charged_micros"`

	// ListEquivalentMicros is what this usage would cost priced at list,
	// independent of what (if anything) was actually charged. Present
	// whenever a list-price figure is known; null when there is no basis
	// to price it. ListBasis is non-nil exactly when this is.
	ListEquivalentMicros *int64 `json:"list_equivalent_micros"`
	// ListBasis says where ListEquivalentMicros came from:
	// BasisProviderReported (a provider supplied the figure directly) or
	// "pricebook@<id>" (peer's own built-in rate table priced the token
	// counts at read time; internal/peer/pricing never writes this value
	// into a stored envelope — see that package's doc comment).
	ListBasis *string `json:"list_basis"`
}

// ProviderBilled is a provider-native charge counter. NanoAmount stays an
// integer even when Copilot also supplies a fractional premium-request cost.
type ProviderBilled struct {
	Unit               string   `json:"unit"`
	NanoAmount         int64    `json:"nano_amount"`
	Status             string   `json:"status"`
	PremiumRequestCost *float64 `json:"premium_request_cost"`
}

const (
	BilledUnitAICredit       = "ai_credit"
	BilledUnitPremiumRequest = "premium_request"
	BilledStatusComplete     = "complete"
	BilledStatusPartial      = "partial"
	BilledStatusUnavailable  = "unavailable"
)

// UnreportedUsage is the explicit-null shape schemas/envelope.v1.json
// requires when a provider supplied no usable counters — an honest absence,
// never an invented zero. Billing defaults to UnknownBilling on the wire
// (Usage's MarshalJSON); a caller with a known billing signal sets the
// field after construction.
func UnreportedUsage() Usage { return Usage{Availability: UsageUnreported, Billing: UnknownBilling()} }

// CaptureFailedUsage is the explicit-null shape for "we expected usage and
// could not capture it," distinct from the provider simply not reporting.
func CaptureFailedUsage() Usage {
	return Usage{Availability: UsageCaptureFailed, Billing: UnknownBilling()}
}

// MarshalJSON substitutes UnknownBilling for a zero-value Billing (Mode ==
// "") so that every existing construction of a Billing value — a literal
// envelope.Usage{...} predating this field, a pricing.Cost that copies
// Billing through unchanged, any future struct that embeds it — still
// writes a schema-valid billing object without edits, WHEREVER that value
// ends up getting marshaled, not only when it happens to be reached
// through Usage. The substitution can only ever produce the
// honest-unknown value, never a derived charge: a caller that forgets to
// set Billing fails safe into "unknown", not into a mode it never observed.
func (b Billing) MarshalJSON() ([]byte, error) {
	if b.Mode == "" {
		b = UnknownBilling()
	}
	type plain Billing
	return json.Marshal(plain(b))
}

type legacyUsage struct {
	Availability UsageAvailability `json:"availability"`
	Input        *int64            `json:"input"`
	Output       *int64            `json:"output"`
	Thinking     *int64            `json:"thinking"`
	CacheRead    *int64            `json:"cache_read"`
	CacheWrite   *int64            `json:"cache_write"`
	CostMicros   *int64            `json:"cost_micros"`
}

// UnmarshalJSON reads both shapes: a current envelope (carrying "billing")
// decodes field-for-field, and a pre-4.0.0 envelope (carrying "cost_micros"
// instead) migrates forward per the 4.0.0 doc comment on Version — its
// cost_micros becomes ListEquivalentMicros at BasisProviderReported, with
// ChargedMicros null and Billing unknown, because a pre-4.0.0 record never
// captured which billing model ran or whether anything was charged.
func (u *Usage) UnmarshalJSON(data []byte) error {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	if _, current := probe["billing"]; current {
		type plain Usage
		var p plain
		if err := json.Unmarshal(data, &p); err != nil {
			return err
		}
		*u = Usage(p)
		return nil
	}
	var legacy legacyUsage
	if err := json.Unmarshal(data, &legacy); err != nil {
		return err
	}
	*u = Usage{
		Availability: legacy.Availability,
		Input:        legacy.Input,
		Output:       legacy.Output,
		Thinking:     legacy.Thinking,
		CacheRead:    legacy.CacheRead,
		CacheWrite:   legacy.CacheWrite,
		Billing:      UnknownBilling(),
	}
	if legacy.CostMicros != nil {
		basis := BasisProviderReported
		u.ListEquivalentMicros = legacy.CostMicros
		u.ListBasis = &basis
	}
	return nil
}

type Response struct {
	SHA256   string `json:"sha256"`
	Store    string `json:"store"`
	BlobPath string `json:"blob_path"`
	Bytes    int64  `json:"bytes"`
}

// VendorLog is a redacted failure diagnostic, separate from the response.
type VendorLog struct {
	SHA256   string `json:"sha256"`
	Store    string `json:"store"`
	BlobPath string `json:"blob_path"`
	Bytes    int64  `json:"bytes"`
}

// Warning is a non-fatal, caller-visible condition that does not change the
// envelope's Status: a seat can report a real, usable success (non-empty
// response) while ALSO reporting that some other in-turn action was
// denied. That is not an error and must not discard the real response
// (ship a case unmapped-in-status and disclosed rather than invent a
// state), but a stderr-only notice with no field is unpinned and easy to
// lose. Warnings is the smallest additive, backward-compatible surface for
// that: an optional array, empty/absent where it does not apply.
type Warning struct {
	// Code is a stable machine token, mirroring Error.Code — e.g.
	// provider_partial_denial. Never free text.
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WarningCodeProviderPartialDenial is the stable machine token for the
// gemini seat's partial-denial warning: a seat reported a real, non-empty
// response while ALSO reporting that some OTHER in-turn tool action was
// denied. Exported so drivers and tests share one literal rather than
// repeating the string.
const WarningCodeProviderPartialDenial = "provider_partial_denial"

// WarningCodeSeatVersionUntested marks a turn that ran on a CLI version peer
// has not tested. Peer writes it, so readers do not label it provider text.
const WarningCodeSeatVersionUntested = "seat_version_untested"

const WarningCodeSearchedThroughPeer = "searched_through_peer"

const WarningCodeKeptCopyUsed = "kept_copy_used"

const WarningCodeNamedSitesMissing = "named_sites_missing"

const WarningCodeNoGitIdentity = "no_git_identity"

const WarningCodeReadsClosed = "reads_closed"

const WarningCodeEditsRefused = "edits_refused"

const WarningCodeNoSandbox = "no_sandbox"

const WarningCodeSetupTokenIgnored = "setup_token_ignored"

const WarningCodeNoComparison = "limits_not_compared"

// WarningCodeCompanyPolicy marks a turn that a company policy kept out of peer's own sandbox.
const WarningCodeCompanyPolicy = "company_policy"

const WarningCodeToolServers = "tool_servers"

// FenceDowngradeReason is the closed, machine-readable cause for a fence
// result that is weaker than the preflight grant.
type FenceDowngradeReason string

const (
	// FenceDowngradeReasonBinaryIdentityChanged means the executable attested
	// before spawn changed before the provider turn finished. The result is
	// retained, but its fence can no longer claim the measured binary ran.
	FenceDowngradeReasonBinaryIdentityChanged FenceDowngradeReason = "binary_identity_changed"
	// FenceDowngradeReasonCompanyPolicy means a company policy for the seat's CLI ruled out peer's own sandbox, so the turn ran in the CLI's.
	FenceDowngradeReasonCompanyPolicy FenceDowngradeReason = "company_policy"
)

// FenceSlatDowngrade records one preflight/result enforcement transition.
// It is evidence for a FenceDowngrade, not a replacement for Envelope.Fence,
// which remains the authoritative result profile.
type FenceSlatDowngrade struct {
	Slat      fence.Slat        `json:"slat"`
	Preflight fence.Enforcement `json:"preflight"`
	Invoke    fence.Enforcement `json:"invoke"`
}

// FenceDowngrade is the durable reason downstream gates use. Slats is present
// when the driver had a complete preflight grant; a missing grant still
// records the reason without inventing modes or transitions.
type FenceDowngrade struct {
	Reason FenceDowngradeReason `json:"reason"`
	Slats  []FenceSlatDowngrade `json:"slats,omitempty"`
}

type LimitCheck struct {
	Verdict          string `json:"verdict"`
	Limit            string `json:"limit,omitempty"`
	InstalledVersion string `json:"installed_version,omitempty"`
	UsedVersion      string `json:"used_version,omitempty"`
}

type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable *bool  `json:"retryable,omitempty"`
	// ProviderHandle is an OPTIONAL, seat-neutral DEBUG handle a provider
	// left behind around a failure (a pre-minted claude session_id, a codex
	// thread id, an agy conversation_id). Its existence is not proof of
	// usability — DISTINCT from Continuation.ID, which is a handle the
	// system acts on (promote.go gates durability claims on it). This
	// field is diagnostic only; do not merge the two.
	ProviderHandle *string `json:"provider_handle,omitempty"`
	// ProviderNotStarted is an in-process fact, never serialized: the
	// driver knows the provider CLI exited before it began a turn (an argv
	// refusal, a bad flag, a crash before its first stream line), so no
	// provider effect can have happened. peer nudge uses it to leave the
	// engagement as it was instead of recording a failed turn. False means
	// "not known to be pre-provider".
	ProviderNotStarted bool `json:"-"`
}

// Status is the closed set schemas/envelope.v1.json requires.
type Status string

const (
	StatusSuccess   Status = "success"
	StatusError     Status = "error"
	StatusRefused   Status = "refused"
	StatusTimeout   Status = "timeout"
	StatusTruncated Status = "truncated"
	StatusCancelled Status = "cancelled"
)

// Envelope is one turn of one engagement, normalized across providers
// (schemas/envelope.v1.json).
// Attachment describes the copied input bytes, never their ambient source path.
type Attachment struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func ValidateAttachment(a Attachment) error {
	if len(a.Name) == 0 || len(a.Name) > 96 || a.Name == "." || a.Name == ".." {
		return fmt.Errorf("envelope: invalid attachment name")
	}
	for _, c := range a.Name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return fmt.Errorf("envelope: invalid attachment name")
		}
	}
	if a.Size < 0 || a.Size > 1<<20 || len(a.SHA256) != hashutil.SHA256HexLength {
		return fmt.Errorf("envelope: invalid attachment size or digest")
	}
	if !hashutil.ValidSHA256Hex(a.SHA256) {
		return fmt.Errorf("envelope: invalid attachment digest")
	}
	return nil
}

type Envelope struct {
	Attachments     []Attachment `json:"attachments,omitempty"`
	EnvelopeVersion string       `json:"envelope_version"`
	EngagementID    string       `json:"engagement_id"`
	Turn            int          `json:"turn"`
	Seat            string       `json:"seat"`
	DriverTier      string       `json:"driver_tier"`
	// Seat fields record executable provenance; auth source names only a credential channel.
	SeatSHA256  *string `json:"seat_sha256,omitempty"`
	SeatVersion *string `json:"seat_version,omitempty"`
	AuthSource  string  `json:"auth_source,omitempty"`
	Status      Status  `json:"status"`
	// FenceDowngrade is the typed cause of a result-fence collapse. Consumers
	// must gate on Reason, never on warning prose or warning codes.
	FenceDowngrade *FenceDowngrade `json:"fence_downgrade,omitempty"`
	LimitCheck     *LimitCheck     `json:"limit_check,omitempty"`
	Continuation   Continuation    `json:"continuation"`
	Model          Model           `json:"model"`
	Usage          Usage           `json:"usage"`
	Fence          fence.Profile   `json:"fence"`
	FenceBasis     fence.Basis     `json:"fence_basis"`
	// WorktreeCaptureSHA names the hire lane's branch tip after this turn's
	// capture — set whenever capture ran without error, whether or not it
	// created a new commit this round. Absent only when capture itself
	// failed or never ran.
	WorktreeCaptureSHA string `json:"worktree_capture_sha,omitempty"`
	// DiffEmpty reports whether WorktreeCaptureSHA's tree is identical to
	// the base it branched from — computed independently
	// of diff_shape/effect_observation, which tracks live dirty-worktree
	// residue, a different question. Nil when no capture commit could be
	// resolved at all (capture failed, or RepoRoot was unavailable).
	DiffEmpty *bool      `json:"diff_empty,omitempty"`
	Response  *Response  `json:"response,omitempty"`
	VendorLog *VendorLog `json:"vendor_log,omitempty"`
	Error     *Error     `json:"error,omitempty"`
	// Warnings is optional and additive — see the Warning type doc. Absent
	// or empty when there is nothing to report.
	Warnings  []Warning `json:"warnings,omitempty"`
	StartedAt string    `json:"started_at"`
	EndedAt   string    `json:"ended_at"`
}

// Validate does the cross-field checks the schema's allOf enforces (a Go
// consumer authoring one of these should not need an AJV run to catch a
// contradiction before it hits disk): non-success needs an error, success
// needs a response, the continuation's kind/id/scope triple is internally
// consistent, and a session-tier driver only uses the session or none
// continuation token namespaces (schemas/envelope.v1.json allOf and
// $defs/continuation allOf).
//
// The continuation rule, spelled out because the schema states it as three
// separate conditionals: kind == "none" <=> id == nil <=> scope ==
// ScopeNone. Equivalently, a non-none kind must carry a non-nil id AND a
// non-none scope (any_session or owning_session) — without this check, a
// continuation built from a caller-supplied Kind with only the ID checked
// could let an invalid Kind with a non-nil ID reach Store unrejected.
func (e *Envelope) Validate() error {
	for _, a := range e.Attachments {
		if err := ValidateAttachment(a); err != nil {
			return err
		}
	}
	if e.Status != StatusSuccess && e.Error == nil {
		return fmt.Errorf("envelope: status %q requires an error object", e.Status)
	}
	if e.Status == StatusSuccess && e.Response == nil {
		return fmt.Errorf("envelope: status success requires a response")
	}
	if err := e.Continuation.validate(); err != nil {
		return fmt.Errorf("envelope: %w", err)
	}
	if e.DriverTier == "session" && e.Continuation.Kind != "session" && e.Continuation.Kind != "none" {
		return fmt.Errorf("envelope: driver_tier %q requires continuation kind %q or %q, got %q", e.DriverTier, "session", "none", e.Continuation.Kind)
	}
	if err := e.Usage.validateBilling(); err != nil {
		return fmt.Errorf("envelope: %w", err)
	}
	return nil
}

// validateBilling guards the one invariant this split exists to
// enforce: charged_micros can equal 0 only on the strength of an OBSERVED
// subscription, never as a stand-in for "we don't know" or as something
// derived from the list-price figure beside it.
// ValidateBilling exports validateBilling for consumers outside this
// package (bridge receipts, which carry a *Usage without a full
// Envelope) that need the same guard: charged_micros=0 only on an
// observed subscription, evidence "none" paired with mode unknown, and
// list_equivalent_micros/list_basis present or null together.
func (u Usage) ValidateBilling() error { return u.validateBilling() }

func (u Usage) validateBilling() error {
	mode := u.Billing.Mode
	if mode == "" {
		mode = BillingUnknown
	}
	switch mode {
	case BillingSubscription, BillingMetered, BillingCredits, BillingUnknown:
	default:
		return fmt.Errorf("usage: billing.mode %q outside the closed set", u.Billing.Mode)
	}
	if u.Billing.Evidence == EvidenceNone && mode != BillingUnknown {
		return fmt.Errorf("usage: billing.evidence \"none\" requires billing.mode %q, got %q", BillingUnknown, mode)
	}
	if u.ChargedMicros != nil && *u.ChargedMicros == 0 && mode != BillingSubscription {
		return fmt.Errorf("usage: charged_micros=0 requires billing.mode %q (observed), got %q — 0 must never stand in for \"unknown\"", BillingSubscription, mode)
	}
	if (u.ListEquivalentMicros == nil) != (u.ListBasis == nil) {
		return fmt.Errorf("usage: list_equivalent_micros and list_basis must be present or null together")
	}
	if u.ProviderBilled == nil {
		return nil
	}
	if mode != BillingCredits || u.Billing.Evidence != EvidenceUsageReport {
		return fmt.Errorf("usage: provider_billed requires billing credits observed by usage_report")
	}
	if u.ProviderBilled.NanoAmount < 0 {
		return fmt.Errorf("usage: provider_billed nano_amount must be non-negative")
	}
	switch u.ProviderBilled.Unit {
	case BilledUnitAICredit, BilledUnitPremiumRequest:
	default:
		return fmt.Errorf("usage: provider_billed unit %q outside the closed set", u.ProviderBilled.Unit)
	}
	switch u.ProviderBilled.Status {
	case BilledStatusComplete, BilledStatusPartial, BilledStatusUnavailable:
	default:
		return fmt.Errorf("usage: provider_billed status %q outside the closed set", u.ProviderBilled.Status)
	}
	if u.ProviderBilled.PremiumRequestCost != nil && *u.ProviderBilled.PremiumRequestCost < 0 {
		return fmt.Errorf("usage: provider_billed premium_request_cost must be non-negative")
	}
	return nil
}

func (c Continuation) validate() error {
	if c.Kind == "none" {
		if c.ID != nil {
			return fmt.Errorf("continuation: kind \"none\" requires a nil id, got %q", *c.ID)
		}
		if c.Scope != ScopeNone {
			return fmt.Errorf("continuation: kind \"none\" requires scope %q, got %q", ScopeNone, c.Scope)
		}
		return nil
	}
	if c.ID == nil {
		return fmt.Errorf("continuation: kind %q requires a non-nil id", c.Kind)
	}
	if c.Scope == ScopeNone {
		return fmt.Errorf("continuation: kind %q requires a non-%q scope, got %q", c.Kind, ScopeNone, ScopeNone)
	}
	return nil
}

// Store writes the envelope as pretty JSON to <root>/<engagement_id>/<turn>.json
// and returns its own sha256 for the engagement_captured/engagement_failed
// event's envelope_ref (schemas/event.v2.json $defs/envelope_ref).
func Store(root string, e *Envelope) (path string, sha256hex string, err error) {
	if err := e.Validate(); err != nil {
		return "", "", err
	}
	dir := filepath.Join(root, e.EngagementID)
	if err := stateroot.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("envelope: mkdir %s: %w", dir, err)
	}
	path = filepath.Join(dir, fmt.Sprintf("%d.json", e.Turn))
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return "", "", fmt.Errorf("envelope: marshal: %w", err)
	}
	data = append(data, '\n')
	if err := fsutil.WriteFile(path, data, 0o644); err != nil {
		return "", "", fmt.Errorf("envelope: write %s: %w", path, err)
	}
	return path, hashutil.SHA256Hex(data), nil
}

// StoreIfAbsent writes e only when its engagement/turn receipt does not
// already exist. It never replaces an existing receipt: callers that race a
// terminal cancellation against a late harvest need the first durable record
// to win. The temporary file plus hard-link publication makes that decision
// atomic without exposing a partial JSON file at path. The envelope root must
// support local hard links; an unsupported filesystem returns a store warning
// without replacing an existing receipt.
func StoreIfAbsent(root string, e *Envelope) (path string, sha256hex string, stored bool, err error) {
	if err := e.Validate(); err != nil {
		return "", "", false, err
	}
	dir := filepath.Join(root, e.EngagementID)
	if err := stateroot.MkdirAll(dir, 0o755); err != nil {
		return "", "", false, fmt.Errorf("envelope: mkdir %s: %w", dir, err)
	}
	path = filepath.Join(dir, fmt.Sprintf("%d.json", e.Turn))
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return "", "", false, fmt.Errorf("envelope: marshal: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".envelope-store-*")
	if err != nil {
		return "", "", false, fmt.Errorf("envelope: create temporary receipt: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", "", false, fmt.Errorf("envelope: write %s: %w", tmpPath, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return "", "", false, fmt.Errorf("envelope: chmod %s: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return "", "", false, fmt.Errorf("envelope: close %s: %w", tmpPath, err)
	}
	failpoint.Hit(failpoint.EnvelopeStoreBeforeCreate)
	if err := os.Link(tmpPath, path); err != nil {
		if os.IsExist(err) {
			return path, "", false, nil
		}
		return "", "", false, fmt.Errorf("envelope: publish %s: %w", path, err)
	}
	failpoint.Hit(failpoint.EnvelopeStoreAfterCreate)
	return path, hashutil.SHA256Hex(data), true, nil
}
