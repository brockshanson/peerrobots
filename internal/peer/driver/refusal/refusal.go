// Package refusal holds the shared vocabulary a provider's own in-band
// decline maps to: the two error codes every driver's
// classifier reduces its seat-specific structural signal to, so the
// refused/error policy cannot drift across seats even though each driver
// keeps parsing its own native wire shape.
//
// What this package deliberately does NOT do: it holds no parser, no
// per-seat struct, and no text-matching helper. Text matching is
// spoofable in both directions by content the seat was handed and is therefore never centralized here as a convenience;
// each driver that maps `CodeProviderRefused` does so from a STRUCTURAL
// signal it measured live (a JSON field, an enumerated status, an exit
// code — never a phrase), or it does not map it at all (the rule:
// ship that seat UNMAPPED and disclosed rather than admit a spoofable
// classifier).
package refusal

const (
	// CodeProviderRefused is envelope.Error.Code for a POSITIVE, in-band
	// declaration that the provider declined the brief — never inferred
	// from the absence of an artifact or of response text (that stays
	// the harvest_output_missing/capture_failed vocabulary; the
	// D3 boundary this spec draws explicitly).
	//
	// `envelope.StatusRefused` is shared with the
	// peer-side fence preflight refusal (ask.go's fence.BasisRefusedCeiling
	// path) — schemas/envelope.v1.json:151's own comment already
	// anticipates this exact split ("a seat's own safety refusal after a
	// turn ran under an applied fence is also status=refused with
	// fence_basis=applied"). The discriminator for "who refused" is this
	// code (fence_violation vs provider_refused) TOGETHER WITH
	// envelope.FenceBasis (refused_ceiling vs applied) — check both, never
	// one alone, so evidence custody is never ambiguous.
	CodeProviderRefused = "provider_refused"

	// CodeProviderOutcomeAmbiguous is envelope.Error.Code for a captured
	// completion signal that carries BOTH a failure account and content
	// (or otherwise cannot be classified as cleanly success or refused).
	// This is StatusError, never a sixth Status value —
	// the closed set stays five wide (envelope.go's own MAJOR-bump
	// precedent for the enum), and "ambiguous" is a code on the existing
	// error status, not a new state to switch over everywhere Status
	// already is.
	CodeProviderOutcomeAmbiguous = "provider_outcome_ambiguous"
)
