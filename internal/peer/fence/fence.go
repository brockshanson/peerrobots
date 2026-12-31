// Package fence implements the structural fence contract: a per-resource
// profile a driver enforces and prints at spawn, compared against a
// caller's structurally declared request (schemas/fence-request.v1.json)
// before launch.
//
// Fence targets are declared structurally, never inferred from brief prose.
// This package is the one place that decision is implemented: Request
// carries only enum modes, never a string a caller could use to smuggle a
// target through.
package fence

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Enforcement states whether a driver has a structural mechanism (enforced),
// mediates the capability through a named broker outside the sandbox
// (brokered), or is merely declaring and not enforcing a slat (honor). Any
// profile with a single "honor" slat must print a warning at spawn.
//
// The three states form a lattice, extending the fence contract's existing
// one-directional review gate:
//
//	enforced  ≥  brokered  ≥  honor
//
// A driver may downgrade a slat along that chain — enforced→honor,
// enforced→brokered, or brokered→honor — as its own call, self-documented in
// Detail, exactly as it already could for enforced→honor
// (agentdef.go:DeriveCeiling implements this for the harness driver's
// built-in rung). Any upgrade requires review, including honor→brokered:
// claiming a broker exists when none is wired is the same class of lie as
// claiming a sandbox parameter that isn't passed. This package has no
// runtime comparisons that need the ranking today — no driver currently
// computes a delta between two Enforcement values at runtime — so the
// lattice is recorded here as the authority a future comparison must use.
type Enforcement string

const (
	Enforced Enforcement = "enforced"
	Honor    Enforcement = "honor"
	// Brokered marks a slat the seat cannot exercise at all, mediated by the
	// orchestrator acting on the seat's behalf outside the sandbox — the
	// worktree.Capture shape (§4.3), generalized: the seat produces
	// artifacts, the parent performs the privileged act. A Brokered slat
	// MUST name its broker in Detail (schemas/fence.v1.json).
	Brokered Enforcement = "brokered"
)

// Slat is one of the five fixed resource dimensions. The set is closed: it is
// schemas/fence.v1.json's own "required" list, not open configuration.
//
// A sixth slat, `git-remote`, was dropped: every enforcement it ever claimed
// was borrowed from `fs` or `net`; it named a TOOL where every other slat
// names a RESOURCE; and no measurement of it could produce an outcome that
// fs and net did not already predict. The residual concern did not vanish
// with the word: it lives on `net`'s Detail, where it is causally true.
type Slat string

const (
	SlatFS       Slat = "fs"
	SlatLedger   Slat = "ledger"
	SlatNet      Slat = "net"
	SlatServices Slat = "services"
	SlatSecrets  Slat = "secrets"
)

// AllSlats is the closed set, in the same order schemas/fence.v1.json declares.
var AllSlats = []Slat{SlatFS, SlatLedger, SlatNet, SlatServices, SlatSecrets}

// ModeUnknown is a sentinel mode value added to every slat's enum in
// schemas/fence.v1.json for the case a profile describes no real run:
// DegenerateProfile's old choice of narrowest-real-mode-plus-honor read as
// "this was asked for and not enforced," which is false when nothing ran at
// all. It is never a valid Request mode and never appears in `rank` — Grant
// never produces it, so a Profile carrying it can only have come from
// DegenerateProfile.
const ModeUnknown = "unknown"

// Basis discriminates why a Profile is attached to an envelope or registry
// row: schemas/envelope.v1.json and schemas/engagement.v1.json both require
// fence_basis. Without it, a refusal's degenerate ceiling and a real applied
// grant were structurally indistinguishable to a downstream reader — both
// are schema-valid five-slat profiles.
type Basis string

const (
	// BasisApplied marks a Profile that was actually granted and is in force
	// for a real (or attempted) provider turn.
	BasisApplied Basis = "applied"
	// BasisRefusedCeiling marks a Profile attached only because every
	// envelope/row requires one, on a turn that never ran: the ceiling that
	// refused the request, or the degenerate stand-in for it.
	BasisRefusedCeiling Basis = "refused_ceiling"
	// BasisNoInvocation marks a Profile attached to an ENGAGEMENT ROW ONLY
	// (schema 3.2.0) — never to an envelope, whose fence_basis enum does not
	// gain this value (a row carrying this basis never itself invokes a
	// provider). It is the parent row a detached `--voices N>1` hire mints
	// to coordinate N sibling voices: the parent grants nothing and runs no
	// turn, so DegenerateProfile() (mode "unknown" on every slat) is the
	// only honest fence to attach, and this basis says why — "no run
	// occurred to determine a mode", not "requested and refused".
	BasisNoInvocation Basis = "no_invocation"
)

var rank = map[Slat]map[string]int{
	SlatFS:       {"readonly": 0, "worktree": 1, "live": 2},
	SlatLedger:   {"none": 0, "read": 1, "write": 2},
	SlatNet:      {"deny": 0, "allow": 1},
	SlatServices: {"deny": 0, "allow": 1},
	SlatSecrets:  {"deny": 0, "inherit": 1},
}

// Request is the caller's structural fence-request document
// (schemas/fence-request.v1.json): the requested mode for every slat, no more.
//
// schemas/fence-request.v1.json wraps each slat's mode in a `{"mode": ...}`
// object (mirroring fence.v1.json's shape minus `enforcement`), not a bare
// string — MarshalJSON/UnmarshalJSON below bridge that so the rest of this
// package can treat a Request as the simpler map[Slat]string it logically
// is, without a schema-conformance gap at the JSON boundary (found by
// validating a real smoke run's registry row against the schema: a bare
// string request round-tripped through encoding/json's default map
// marshaling and failed AJV's "must be object" check).
type Request map[Slat]string

type requestSlatJSON struct {
	Mode string `json:"mode"`
}

// MarshalJSON renders each slat as schemas/fence-request.v1.json expects:
// {"<slat>": {"mode": "<mode>"}, ...}.
func (r Request) MarshalJSON() ([]byte, error) {
	out := make(map[string]requestSlatJSON, len(r))
	for slat, mode := range r {
		out[string(slat)] = requestSlatJSON{Mode: mode}
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads the schema's {"<slat>": {"mode": "<mode>"}} shape back
// into the flat map[Slat]string this package operates on.
func (r *Request) UnmarshalJSON(data []byte) error {
	var raw map[string]requestSlatJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := make(Request, len(raw))
	for slat, v := range raw {
		out[Slat(slat)] = v.Mode
	}
	*r = out
	return nil
}

// Enforcer names WHO holds the mechanism behind an enforcement claim, as
// distinct from Enforcement, which says WHAT KIND of claim it is.
//
// Keeping the two axes separate matters: a field carrying only
// enforced|honor|brokered cannot distinguish "nothing stops this" from "the
// PROVIDER stops this, by a mechanism we neither own nor can audit." Those
// are different facts about the same seat, and the second one moves — when
// codex's `network_proxy` graduates out of experimental, the honest edit is
// a value change here, not a second schema migration.
//
// This is deliberately NOT a lattice. `peer` and `provider` are not ordered
// against each other: a provider-operated mechanism can be stronger than
// anything we could wire (capability omission at the roster level) or weaker
// (a documented config key that is silently inert — measured for codex's
// tools.web_search under --strict-config). Strength is Enforcement's axis.
// This one is only ever "who".
type Enforcer string

const (
	// EnforcerNone is the only honest enforcer for an Honor claim: no
	// mechanism of any kind stands behind it.
	EnforcerNone Enforcer = "none"
	// EnforcerPeer marks a mechanism THIS codebase wires and can point at
	// in its own source — a sandbox flag, an argv tool denylist, an omitted
	// capability. It covers OS-level mechanisms too (Seatbelt, bubblewrap):
	// the question this field answers is who chose and wired the mechanism,
	// not which kernel executes it.
	EnforcerPeer Enforcer = "peer"
	// EnforcerProvider marks a mechanism the model provider operates on its
	// own infrastructure — Anthropic's domain-scoped permission rules,
	// codex's network_proxy. It is a real constraint and saying `honor` of
	// it would be a lie in the other direction; it is also one we cannot
	// audit from here, which is exactly why it is named rather than folded
	// into `peer`.
	EnforcerProvider Enforcer = "provider"
)

// HonorReason classifies WHY an `honor` slat or sub-claim is honor rather
// than enforced. `enforcement: honor` says only "declared, not enforced";
// every honor cell is actually one of a small number of reasons, and the
// reasons have different next actions — one is a measurement away, one is
// an argv away, one needs a vendor. This type makes that machine-readable
// so the honor count is re-derivable by a test (TestHonorReasonTally)
// instead of remembered in prose.
//
// Assignment procedure (ask in order, stop at the first yes): no lever
// anywhere, any vendor, any mechanism -> Structural. Slat is a function of
// other slats -> Underived. No mechanism for this cell in this driver, and
// none exposed by the vendor -> Unbuilt. Mechanism exposed but never wired
// here -> Unset. Wired but no clean measurement -> Unmeasured. Tie-break
// when a cell has several candidate levers: class the nearest one to
// enforced (an Unmeasured wired lever outranks an Unset unwired one).
type HonorReason string

const (
	// ReasonUnset marks a lever that exists in the vendor's CLI or in this
	// driver's own surface, never pulled for this slat: net-local on claude
	// read honor for its whole history until argv was added to pull it.
	ReasonUnset HonorReason = "unset"
	// ReasonUnbuilt marks a cell with no mechanism at all: either this
	// driver has no sandbox for the slat, or the only mechanism that would
	// reach it (capability omission for provider-mediated egress) is not
	// exposed by this vendor. "Unbuilt upstream" is still unbuilt.
	ReasonUnbuilt HonorReason = "unbuilt"
	// ReasonUnmeasured marks a wired mechanism with no clean probe leg on
	// this host, including when a provenance gate (agy version, platform,
	// env rehearsal) collapsed the ceiling before the probe could run — the
	// gate is named in Detail.
	ReasonUnmeasured HonorReason = "unmeasured"
	// ReasonUnderived marks a slat that is not a primitive: its word is a
	// function of other slats' words, so its own class is not independently
	// assignable. Zero members since the only such slat (git-remote) was
	// dropped; pinned by TestHonorReasonTally.
	ReasonUnderived HonorReason = "underived"
	// ReasonStructural marks a cell with no lever of ANY kind, by any
	// party — not merely no lever of the kind that was looked for. Zero
	// members; pinned by TestHonorReasonTally. Treat any claim of this
	// reason with suspicion: an omission lever is easy to miss.
	ReasonStructural HonorReason = "structural"
)

// SubClaimName is the identity of one decomposed half of a slat. The set is
// closed per slat (see subClaimNames): a sub-claim is a REFINEMENT of an
// existing slat, never a place to smuggle in a sixth resource dimension.
type SubClaimName string

const (
	// SubNetLocal is the seat's own process egress from this host: the
	// connection a sandbox can see and a kernel can refuse.
	SubNetLocal SubClaimName = "net-local"
	// SubNetMediated is the provider-side web tool fetching from provider
	// infrastructure. It rides the same connection as the model call
	// itself, so no process-boundary mechanism on this host can reach it
	// (measured). The only lever that does is capability omission — never
	// emitting the tool — and only one of three vendors exposes it today.
	SubNetMediated SubClaimName = "net-mediated"
)

var subClaimNames = map[Slat][]SubClaimName{
	SlatNet: {SubNetLocal, SubNetMediated},
}

var enforcementRank = map[Enforcement]int{
	Honor:    0,
	Brokered: 1,
	Enforced: 2,
}

// SubClaim is one decomposed half of a slat: the same Mode/Enforcement/Detail
// vocabulary the parent slat uses, plus the two axes the parent cannot carry
// (EnforcedBy, Scope).
//
// MODE MEANS THE SAME THING HERE AS ON THE PARENT, and getting this wrong
// inverts the whole structure. Mode is the DECLARED POSTURE — what the fence
// says the seat may do. Enforcement is the honest half: whether anything
// backs it. So gemini's net-mediated sub-claim is `deny` with
// enforcement=honor, enforced_by=none — "deny is what we ask for, and
// nothing at all makes it true" — NOT `allow`. Reading Mode as "what the
// seat can actually reach" would make every honor slat in the tree change
// its mode word, which is not what any of them mean.
type SubClaim struct {
	Name        SubClaimName `json:"name"`
	Mode        string       `json:"mode"`
	Enforcement Enforcement  `json:"enforcement"`
	// HonorReason classifies why Enforcement is Honor on this half.
	// Required exactly when Enforcement == Honor; a sub-claim is a
	// primitive by construction, so ReasonUnderived must never appear
	// here. Checked, not assumed (CheckHonorReasons).
	HonorReason HonorReason `json:"honor_reason,omitempty"`
	// EnforcedBy names who holds the mechanism. Honor claims carry
	// EnforcerNone; that pairing is checked, not assumed (CheckSubClaims).
	EnforcedBy Enforcer `json:"enforced_by"`
	// Scope narrows Mode to a named set of targets — hosts or domains for
	// net. Empty means unscoped, which is what every sub-claim in the tree
	// is today.
	//
	// It exists now, unpopulated: Mode is a plain string and can never say
	// "allow, scoped to these hosts" on its own, so a future caller that
	// needs to express that scope has somewhere to put it without a second
	// migration across every caller. A scope nobody enforces is prose, so
	// a non-empty Scope requires an EnforcedBy other than none.
	Scope []string `json:"scope,omitempty"`
	// Detail is this half's own evidence, same discipline as the parent's:
	// the mechanism backing an enforced claim, or the measurement that
	// found there is none.
	Detail *string `json:"detail,omitempty"`
	// Summary and How are this half's user-facing text; see the same
	// fields on SlatProfile. Not serialized.
	Summary string `json:"-"`
	How     string `json:"-"`
}

// SlatProfile is one slat's granted mode plus the honest enforcement claim
// and optional human-readable detail, mirroring schemas/fence.v1.json's
// $defs/slat.
//
// SubClaims is optional and lands on the CEILING and PROFILE sides only —
// never on Request. That asymmetry is deliberate, not an implementation
// shortcut: adding the field to Request "for symmetry" was considered and
// rejected. A request is the CALLER's document and the system must either
// honor it or refuse it with a typed Violation; no caller can control
// net-mediated on any seat today (codex's config key for it is inert under
// --strict-config; gemini exposes no lever at all), so a required request
// field for it could be neither honored nor refused. The ceiling side has
// no such problem: net-mediated is a property of the seat you hired, not
// of the job you sent.
type SlatProfile struct {
	Mode        string      `json:"mode"`
	Enforcement Enforcement `json:"enforcement"`
	// HonorReason classifies why Enforcement is Honor on this slat.
	// Required exactly when Enforcement == Honor, except when Mode ==
	// ModeUnknown (DegenerateProfile's refusal placeholder). Checked, not
	// assumed (CheckHonorReasons). When this slat carries SubClaims and is
	// itself Honor, this is the roll-up of the honor sub-claim's own
	// reason: the class farther from enforced on the ladder unmeasured <
	// unset < unbuilt < structural when both halves disagree (underived
	// never sits on a sub-claim).
	HonorReason HonorReason `json:"honor_reason,omitempty"`
	Detail      *string     `json:"detail,omitempty"`
	SubClaims   []SubClaim  `json:"sub_claims,omitempty"`
	// Summary is ONE sentence, in the user's terms, saying what this slat
	// holds or does not hold and what that means for them. How is the
	// mechanism behind it for a reader (usually an agent) who wants it:
	// the sandbox, the flags, the platform and vendor CLI version it was
	// measured on. Both must stand on their own — no issue ids, test
	// names, or repo-internal paths (CheckUserText) — because they are
	// what `peer help seats --why` prints, while Detail stays the
	// maintainer's provenance record. A driver that writes neither gets
	// PlainSummary/PlainHow's generic text, never Detail.
	//
	// json:"-" on purpose: the wire fence (schemas/fence.v1.json) is
	// unchanged; these exist for the help surface, which reads them off a
	// live Profile in-process.
	Summary string `json:"-"`
	How     string `json:"-"`
}

// Profile is the full five-slat granted fence, schemas/fence.v1.json.
type Profile map[Slat]SlatProfile

// Ceiling is what a driver reports it can enforce for each slat — the most
// permissive mode it can grant, plus whether that grant is structural. A
// Driver.Fence implementation builds one of these from what it actually
// wires into the provider invocation, never from aspiration: it must never
// return an aspirational profile.
type Ceiling map[Slat]SlatProfile

// Violation names a request that could not be granted.
type Violation struct {
	Slat        Slat
	Requested   string
	CeilingMode string
}

func (v Violation) Error() string {
	return fmt.Sprintf("fence_violation: limit %q requested %q exceeds enforceable ceiling %q", v.Slat, v.Requested, v.CeilingMode)
}

// Grant compares a Request against a Ceiling. Exceeding the ceiling on any
// slat is a typed refusal: the caller gets the first violation found, in
// AllSlats order, so the refusal is deterministic. A successful grant
// echoes the ceiling's enforcement claim for every slat the caller
// requested, at the mode the caller requested (never wider than asked,
// even if the ceiling would allow it).
//
// On a Violation, the returned Profile is not nil: it is the driver's
// enforceable ceiling, echoed as a Profile, so a caller building a refusal
// envelope still has a schema-conforming five-slat fence to attach — every
// envelope requires one (schemas/envelope.v1.json), a refused turn
// included.
func Grant(req Request, ceil Ceiling) (Profile, error) {
	ceilingProfile := make(Profile, len(AllSlats))
	for _, slat := range AllSlats {
		if cs, ok := ceil[slat]; ok {
			ceilingProfile[slat] = cs
		}
	}

	granted := make(Profile, len(AllSlats))
	for _, slat := range AllSlats {
		reqMode, ok := req[slat]
		if !ok {
			return nil, fmt.Errorf("fence: request missing required limit %q", slat)
		}
		ceilSlat, ok := ceil[slat]
		if !ok {
			return nil, fmt.Errorf("fence: driver ceiling missing required limit %q", slat)
		}
		reqRank, ok := rank[slat][reqMode]
		if !ok {
			return nil, fmt.Errorf("fence: limit %q requested unknown mode %q", slat, reqMode)
		}
		ceilRank, ok := rank[slat][ceilSlat.Mode]
		if !ok {
			return nil, fmt.Errorf("fence: limit %q ceiling has unknown mode %q", slat, ceilSlat.Mode)
		}
		if reqRank > ceilRank {
			return ceilingProfile, Violation{Slat: slat, Requested: reqMode, CeilingMode: ceilSlat.Mode}
		}
		granted[slat] = SlatProfile{
			Mode:        reqMode,
			Enforcement: ceilSlat.Enforcement,
			HonorReason: ceilSlat.HonorReason,
			Detail:      ceilSlat.Detail,
			SubClaims:   narrowSubClaims(slat, ceilSlat.SubClaims, reqMode),
			Summary:     ceilSlat.Summary,
			How:         ceilSlat.How,
		}
	}
	return granted, nil
}

func narrowSubClaims(slat Slat, subs []SubClaim, grantedMode string) []SubClaim {
	if len(subs) == 0 {
		return nil
	}
	grantedRank, ok := rank[slat][grantedMode]
	out := make([]SubClaim, len(subs))
	copy(out, subs)
	if !ok {
		return out
	}
	for i := range out {
		if r, known := rank[slat][out[i].Mode]; known && r > grantedRank {
			out[i].Mode = grantedMode
		}
	}
	return out
}

// SubClaimFinding is one way a slat's sub-claims fail to be an honest
// decomposition of the slat itself.
//
// This type exists because the sub-claim field is a SECOND PLACE A SEAT CAN
// CLAIM MORE THAN IT DELIVERS. The honesty check ships WITH the field
// rather than behind it.
type SubClaimFinding struct {
	Slat Slat
	// Name is the offending sub-claim, or "" for a finding about the set as
	// a whole (a missing half, a duplicate, a slat that may not decompose).
	Name SubClaimName
	// Kind is "malformed" for a sub-claim that is not well-formed on its
	// own terms, or "over-claim" for one whose parent slat summarises it
	// more favourably than it deserves.
	Kind    string
	Message string
}

func (f SubClaimFinding) Error() string {
	if f.Name == "" {
		return fmt.Sprintf("fence: limit %q sub-claims %s: %s", f.Slat, f.Kind, f.Message)
	}
	return fmt.Sprintf("fence: limit %q sub-claim %q %s: %s", f.Slat, f.Name, f.Kind, f.Message)
}

// CheckSubClaims reports every way the sub-claims in a set of slat profiles
// fail to be an honest decomposition. It takes the underlying map type so a
// caller may pass either a Profile or a Ceiling (both convert without a
// copy); it returns findings in AllSlats order, then declaration order, so
// two runs over the same input compare byte-for-byte.
//
// A nil/empty result means every slat either carries no sub-claims (silence,
// which is always honest) or carries a set that says nothing its parent
// triple does not already concede.
//
// THE TWO OVER-CLAIM RULES, and why they are the ones that matter:
//
//  1. MODE. No sub-claim may declare a posture more permissive than its
//     parent slat declares. A parent saying `deny` while one of its halves
//     says `allow` is a summary that hides the wider half — the reader who
//     stops at the parent line, which is every reader, is misled.
//
//  2. ENFORCEMENT. A parent may claim no more enforcement than its WEAKEST
//     half, on the enforced ≥ brokered ≥ honor lattice: a slat is only as
//     backed as the part of it nothing backs, and a parent that averages
//     its halves into `enforced` is asserting a mechanism that does not
//     exist for half the resource.
//
// EnforcedBy is deliberately NOT rolled up. It is an identity, not a
// strength, and a slat whose halves are held by different parties has no
// single honest answer — which is the fact the sub-claims exist to publish,
// not one to average away.
//
// RULE 2 IS A CAP, NOT A DERIVATION, AND THE ASYMMETRY IS LOAD-BEARING.
// This function CAPS a parent at its weakest half; it never RAISES a parent
// to match its halves. A slat whose halves are both `enforced` while the
// parent still reads `honor` produces ZERO findings here, and that is
// correct — under-claiming is not dishonest, so it is not this function's
// business.
//
// It is already pinned, not merely intended: the last assertion in
// TestCheckSubClaims_EnforcementOverClaim feeds an honor parent over two
// stronger halves and requires ZERO findings.
//
// The consequence is easy to get backwards and worth stating outright: a
// driver whose halves become enforced MUST raise the parent word itself, in
// its own Fence(), because nothing in this file will do it and nothing in
// this file will complain. That is not hypothetical — claude.go's
// netProfile is exactly that case: its parent `net` word is asserted
// deliberately rather than derived. A reader who assumes the checker forces
// the rollup would not know to look for the assertion, and would not notice
// if a later refactor dropped it.
//
// So if you are here to simplify these two rules into one symmetric
// "parent == weakest half" check: that would be a behaviour change, not a
// cleanup. It would start reporting findings against honest
// under-claims — including every silent seat that has not decomposed a slat
// at all — and it would move the decision about what a parent word says out
// of the driver that knows its own mechanisms and into a generic checker
// that does not.
func CheckSubClaims(slats map[Slat]SlatProfile) []SubClaimFinding {
	var findings []SubClaimFinding
	for _, slat := range AllSlats {
		sp, ok := slats[slat]
		if !ok || len(sp.SubClaims) == 0 {
			continue
		}
		findings = append(findings, checkSlatSubClaims(slat, sp)...)
	}
	return findings
}

func checkSlatSubClaims(slat Slat, sp SlatProfile) []SubClaimFinding {
	var findings []SubClaimFinding
	add := func(name SubClaimName, kind, msg string) {
		findings = append(findings, SubClaimFinding{Slat: slat, Name: name, Kind: kind, Message: msg})
	}

	allowed, decomposable := subClaimNames[slat]
	if !decomposable {
		add("", "malformed", fmt.Sprintf("limit carries %d sub-claims but is not decomposable; the decomposable set is closed", len(sp.SubClaims)))
		return findings
	}

	seen := make(map[SubClaimName]bool, len(sp.SubClaims))
	for _, sub := range sp.SubClaims {
		known := false
		for _, n := range allowed {
			if sub.Name == n {
				known = true
				break
			}
		}
		if !known {
			add(sub.Name, "malformed", fmt.Sprintf("unknown sub-claim name for limit %q", slat))
			continue
		}
		if seen[sub.Name] {
			add(sub.Name, "malformed", "declared more than once")
			continue
		}
		seen[sub.Name] = true

		if _, ok := rank[slat][sub.Mode]; !ok && sub.Mode != ModeUnknown {
			add(sub.Name, "malformed", fmt.Sprintf("unknown mode %q for limit %q", sub.Mode, slat))
		}
		if _, ok := enforcementRank[sub.Enforcement]; !ok {
			add(sub.Name, "malformed", fmt.Sprintf("unknown enforcement %q", sub.Enforcement))
		}
		switch {
		case sub.Enforcement == Honor && sub.EnforcedBy != EnforcerNone:
			add(sub.Name, "malformed", fmt.Sprintf("enforcement %q must carry enforced_by %q, has %q", Honor, EnforcerNone, sub.EnforcedBy))
		case sub.Enforcement != Honor && sub.EnforcedBy == EnforcerNone:
			add(sub.Name, "malformed", fmt.Sprintf("enforcement %q claims a mechanism but names no enforcer", sub.Enforcement))
		}
		if sub.EnforcedBy != EnforcerNone && sub.EnforcedBy != EnforcerPeer && sub.EnforcedBy != EnforcerProvider {
			add(sub.Name, "malformed", fmt.Sprintf("unknown enforced_by %q", sub.EnforcedBy))
		}
		if len(sub.Scope) > 0 && sub.EnforcedBy == EnforcerNone {
			add(sub.Name, "malformed", "carries a scope with no enforcer; an unenforced scope is prose, not a fence")
		}
		for _, target := range sub.Scope {
			if strings.TrimSpace(target) == "" {
				add(sub.Name, "malformed", "scope carries an empty target")
			}
		}

		subRank, subOK := rank[slat][sub.Mode]
		parentRank, parentOK := rank[slat][sp.Mode]
		if subOK && parentOK && subRank > parentRank {
			add(sub.Name, "over-claim", fmt.Sprintf(
				"declares mode %q, more permissive than the parent limit's %q", sub.Mode, sp.Mode))
		}
	}

	for _, n := range allowed {
		if !seen[n] {
			add(n, "malformed", fmt.Sprintf(
				"missing; limit %q decomposes into %s and a partial decomposition names the enforced half while hiding the other", slat, joinSubClaimNames(allowed)))
		}
	}

	weakest, weakestName := -1, SubClaimName("")
	for _, sub := range sp.SubClaims {
		r, ok := enforcementRank[sub.Enforcement]
		if !ok {
			continue
		}
		if weakest < 0 || r < weakest {
			weakest, weakestName = r, sub.Name
		}
	}
	if parentEnf, ok := enforcementRank[sp.Enforcement]; ok && weakest >= 0 && parentEnf > weakest {
		add(weakestName, "over-claim", fmt.Sprintf(
			"parent declares enforcement %q, but its weakest half %q is only %q; a limit is no more enforced than the part of it nothing backs",
			sp.Enforcement, weakestName, weakestEnforcementName(weakest)))
	}

	return findings
}

func weakestEnforcementName(r int) Enforcement {
	for enf, got := range enforcementRank {
		if got == r {
			return enf
		}
	}
	return ""
}

func joinSubClaimNames(names []SubClaimName) string {
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = string(n)
	}
	return strings.Join(parts, " + ")
}

// HonorReasonFinding is one way a slat's or sub-claim's HonorReason fails to
// pair honestly with its own Enforcement — the honor_reason counterpart to
// SubClaimFinding.
type HonorReasonFinding struct {
	Slat Slat
	// Name is the offending sub-claim, or "" for a finding about the slat
	// itself (including the parent/sub-claim roll-up mismatch).
	Name SubClaimName
	// Kind names which pairing rule failed: "missing" (honor with no
	// reason), "unpaired" (a reason on a non-honor cell),
	// "underived-on-subclaim" (ReasonUnderived on a sub-claim, which is
	// forbidden), or "rollup-mismatch" (a honor parent's reason disagrees
	// with the roll-up of its honor sub-claim).
	Kind    string
	Message string
}

func (f HonorReasonFinding) Error() string {
	if f.Name == "" {
		return fmt.Sprintf("fence: limit %q honor_reason %s: %s", f.Slat, f.Kind, f.Message)
	}
	return fmt.Sprintf("fence: limit %q sub-claim %q honor_reason %s: %s", f.Slat, f.Name, f.Kind, f.Message)
}

var honorReasonLadder = map[HonorReason]int{
	ReasonUnmeasured: 0,
	ReasonUnset:      1,
	ReasonUnbuilt:    2,
	ReasonStructural: 3,
}

func fartherFromEnforced(a, b HonorReason) bool {
	ra, aok := honorReasonLadder[a]
	rb, bok := honorReasonLadder[b]
	if !aok {
		return false
	}
	if !bok {
		return true
	}
	return ra > rb
}

// CheckHonorReasons reports every way a set of slat profiles' HonorReason
// fields fail to be an honest pairing with their own Enforcement. Like
// CheckSubClaims, it takes the underlying map type so a caller may pass
// either a Profile or a Ceiling, and it is a ceiling-side / derivation-time
// check: fence.Request never carries this field, the same asymmetry
// CheckSubClaims already documents, so this is called from unit tests over
// derivation branches, never from the ask/hire hot path — putting it there
// would cost a check on every spawn to catch a bug that only a code change
// can introduce.
func CheckHonorReasons(slats map[Slat]SlatProfile) []HonorReasonFinding {
	var findings []HonorReasonFinding
	for _, slat := range AllSlats {
		sp, ok := slats[slat]
		if !ok {
			continue
		}
		findings = append(findings, checkSlatHonorReason(slat, sp)...)
	}
	return findings
}

func checkSlatHonorReason(slat Slat, sp SlatProfile) []HonorReasonFinding {
	var findings []HonorReasonFinding
	add := func(name SubClaimName, kind, msg string) {
		findings = append(findings, HonorReasonFinding{Slat: slat, Name: name, Kind: kind, Message: msg})
	}

	exempt := sp.Mode == ModeUnknown
	switch {
	case sp.Enforcement == Honor && sp.HonorReason == "" && !exempt:
		add("", "missing", "not enforced, but honor_reason is empty")
	case sp.Enforcement != Honor && sp.HonorReason != "":
		add("", "unpaired", fmt.Sprintf(
			"enforcement is %q but honor_reason %q is set; only an unenforced limit carries a reason", sp.Enforcement, sp.HonorReason))
	}

	var honorSubReasons []HonorReason
	for i := range sp.SubClaims {
		sub := &sp.SubClaims[i]
		switch {
		case sub.Enforcement == Honor && sub.HonorReason == "":
			add(sub.Name, "missing", "not enforced, but honor_reason is empty")
		case sub.Enforcement != Honor && sub.HonorReason != "":
			add(sub.Name, "unpaired", fmt.Sprintf(
				"enforcement is %q but honor_reason %q is set; only an unenforced limit carries a reason", sub.Enforcement, sub.HonorReason))
		}
		if sub.HonorReason == ReasonUnderived {
			add(sub.Name, "underived-on-subclaim", "sub-claims are primitives by construction; underived may not appear on one")
		}
		if sub.Enforcement == Honor && sub.HonorReason != "" {
			honorSubReasons = append(honorSubReasons, sub.HonorReason)
		}
	}

	if len(honorSubReasons) > 0 && sp.Enforcement == Honor && sp.HonorReason != "" {
		want := honorSubReasons[0]
		for _, r := range honorSubReasons[1:] {
			if fartherFromEnforced(r, want) {
				want = r
			}
		}
		if sp.HonorReason != want {
			add("", "rollup-mismatch", fmt.Sprintf(
				"parent honor_reason %q does not match its unenforced sub-claims' roll-up %q (§2.3)", sp.HonorReason, want))
		}
	}

	return findings
}

// HasHonorSlat reports whether any slat in the profile is merely honored,
// not structurally enforced — the trigger for the spawn-time warning.
func HasHonorSlat(p Profile) bool {
	for _, slat := range AllSlats {
		if p[slat].Enforcement == Honor {
			return true
		}
	}
	return false
}

// HonorSlats returns the merely-honored slats in AllSlats order, and the
// rest, so a caller can say WHICH part of the posture is declared and which
// is enforced.
//
// The second return value is deliberately not named `structural`: that word
// is reserved for ReasonStructural, which means the OPPOSITE of what this
// function would have meant by it — "enforced (or brokered)" versus "no
// lever of any kind". Naming it `enforced` instead keeps the package from
// contradicting itself.
func HonorSlats(p Profile) (honor, enforced []Slat) {
	for _, slat := range AllSlats {
		if p[slat].Enforcement == Honor {
			honor = append(honor, slat)
		} else {
			enforced = append(enforced, slat)
		}
	}
	return honor, enforced
}

// WarningLine renders the spawn-time warning, naming the slats rather than
// merely asserting that one exists.
//
// A constant line would fire on every call with identical text, which trains
// the reader to skip it. Naming the slats makes the line differ by seat, and
// makes a DOWNGRADE visible as a change in a line the caller already reads.
//
// Returns "" when nothing is honored, so the caller prints nothing.
//
// This line deliberately does not cite itself by section number — do not
// shorten or remove the slat naming that follows it; that naming is the
// whole fix. `peer help seats --why` (cmd/peer/help.go) is where the actual
// "why" for each named slat lives; this line only names.
func WarningLine(subject string, p Profile) string {
	honor, enforced := HonorSlats(p)
	if len(honor) == 0 || OnlyKnownSecretsGap(p) {
		return ""
	}
	line := fmt.Sprintf("peer: warning: fence for %s — not enforced (the agent is only asked to comply): %s", subject, joinSlats(honor))
	if len(enforced) > 0 {
		line += fmt.Sprintf("; enforced: %s", joinSlats(enforced))
	}
	return line
}

// OnlyKnownSecretsGap reports a posture whose one unenforced limit is secrets,
// for want of any mechanism: every measured macOS seat with a shell. A warning
// on every one of those runs says nothing new, so WarningLine leaves it to the
// line under the answer.
func OnlyKnownSecretsGap(p Profile) bool {
	honor, _ := HonorSlats(p)
	return len(honor) == 1 && honor[0] == SlatSecrets && p[SlatSecrets].HonorReason == ReasonUnbuilt
}

func joinSlats(slats []Slat) string {
	parts := make([]string, len(slats))
	for i, s := range slats {
		parts[i] = Label(s)
	}
	return strings.Join(parts, ", ")
}

// MinimalRequest is the fence-request an obligation-free `ask` uses when
// the caller supplies no explicit --fence flags: the narrowest mode on
// every slat, since ask has no fs writes, no ledger touch, and no need to
// leave the machine.
func MinimalRequest() Request {
	return Request{
		SlatFS:       "readonly",
		SlatLedger:   "none",
		SlatNet:      "deny",
		SlatServices: "deny",
		SlatSecrets:  "deny",
	}
}

// DegenerateProfile is the schema-valid fence to record when a refusal path
// has no real profile to attach — Grant's non-Violation errors (malformed
// request, incomplete ceiling) return a nil Profile, and a Violation's own
// ceilingProfile can itself be partial when the ceiling it was built from is
// missing slats (see IsComplete) — but every envelope and registry row
// requires a full five-slat fence (schemas/fence.v1.json). Mode "unknown"
// on every slat, enforcement "honor": nothing ran, so neither a real mode
// nor a structural claim would be honest. A narrowest-real-mode choice
// (e.g. "readonly" / "none" / "deny") would read as "requested and not
// enforced" instead — a claim about a run that never happened.
func DegenerateProfile() Profile {
	p := make(Profile, len(AllSlats))
	for _, slat := range AllSlats {
		p[slat] = SlatProfile{Mode: ModeUnknown, Enforcement: Honor}
	}
	return p
}

// IsComplete reports whether p carries a valid, non-empty mode for every
// slat in AllSlats. Grant's Violation path returns a ceilingProfile built
// only from whatever slats the driver's Ceiling actually had — if the
// Ceiling itself is missing a slat (an incomplete driver, not a bug in this
// package), the resulting Profile is short a key and fails fence.v1.json's
// five-slat `required`. A caller building a refusal envelope must substitute
// DegenerateProfile in that case rather than attach the partial profile.
func IsComplete(p Profile) bool {
	if p == nil {
		return false
	}
	for _, slat := range AllSlats {
		sp, ok := p[slat]
		if !ok || sp.Mode == "" {
			return false
		}
	}
	return true
}

// HonorAll builds a Ceiling that honors every slat in AllSlats at the mode
// given for it in modes, all carrying the same reason as Detail. It is the
// shared shape behind two drivers' identically-structured "everything is
// merely honored" ceilings (gemini's honorEverything, harness's
// honorCeiling) — only the per-slat modes differ between callers, so this
// factors out the loop, not the modes.
// class is the caller-supplied HonorReason every minted slat carries: the
// two current callers differ on which reason applies (gemini's
// honorEverything is a gate-collapse, ReasonUnmeasured; harness's
// honorCeiling has no mechanism at all, ReasonUnbuilt), so this takes the
// class as a parameter rather than defaulting one silently.
func HonorAll(modes map[Slat]string, reason string, class HonorReason) Ceiling {
	ceil := Ceiling{}
	for _, slat := range AllSlats {
		ceil[slat] = SlatProfile{Mode: modes[slat], Enforcement: Honor, HonorReason: class, Detail: Detail(reason)}
	}
	return ceil
}

// detail is a small helper for building a *string inline.
func Detail(s string) *string { return &s }
