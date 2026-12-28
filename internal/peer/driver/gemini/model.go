package gemini

import (
	"regexp"
	"strings"
)

// DefaultModel matches the operator's pinned GEMINI_MODEL. agy's model
// catalog is served per account and changes between releases: a slug valid
// under one agy version can be rejected outright by another ("not
// recognized as a known model"), so this constant needs periodic
// reverification against `agy models` rather than being treated as
// permanent. See docs/reference/agy-capabilities.md for the catalog this
// was checked against, and gemini-consult.sh's own fallback resolution
// order: GEMINI_MODEL env, else the pinned ~/.gemini/antigravity-cli/settings.json
// value, else this constant. Reading the user's global agy settings.json
// from a Go driver would reach outside the repo for a value the shared
// resolver's caller can already override; ask's ModelRequested plumbing
// exists for exactly that override path.
//
// Model resolution itself (env precedence, the GEMINI_MODEL deprecation
// alias, the --model flag) lives in the one shared resolver,
// internal/peer/askseat.ResolveModel — this driver package does not
// implement its own.
const DefaultModel = "gemini-4-hydrogen-medium"

var propagatingLine = regexp.MustCompile(`Propagating selected model override to backend: label="([^"]*)"`)

// ResolveObservedLabel scans agy's --log-file output for the last
// "Propagating selected model override to backend" line, which is the only
// trustworthy post-completion record of what agy actually ran (verified
// against agy 1.1.9/1.1.10 with --output-format json — the JSON envelope
// itself carries no model field at all). Stream-json's earlier init.model is
// an additive confirmation, not a replacement for this authoritative
// source; see ResolveObservedInitModel. Returns "" if the line never
// appears, which the driver records as an honest unverified absence rather
// than trusting the request.
func ResolveObservedLabel(logData []byte) string {
	matches := propagatingLine.FindAllSubmatch(logData, -1)
	if len(matches) == 0 {
		return ""
	}
	return string(matches[len(matches)-1][1])
}

var normalizeStrip = regexp.MustCompile(`[()]`)
var normalizeSpace = regexp.MustCompile(`\s+`)

// NormalizeModel maps both agy's LABEL form ("Gemini 3.5 Flash (Medium)")
// and the SLUG form ("gemini-3.5-flash-medium") onto the same string,
// porting lib/model-normalize.sh's _gc_normalize_model so the Go driver and
// the shell wrapper agree on what "the same model" means. Without this, a
// correct run reads as an off-menu mismatch every time — the slug and label
// never compare equal as plain strings.
func NormalizeModel(s string) string {
	s = strings.ToLower(s)
	s = normalizeStrip.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	s = normalizeSpace.ReplaceAllString(s, "-")
	return s
}

var versionSegment = regexp.MustCompile(`-\d+(\.\d+)*(-|$)`)

// agy 1.6 logs "Gemini Hydrogen (Medium)" for gemini-4-hydrogen-medium; a label with no version contradicts none.
func labelNamesModel(label, slug string) bool {
	l, s := NormalizeModel(label), NormalizeModel(slug)
	return l == s || (!versionSegment.MatchString(l) && l == versionSegment.ReplaceAllString(s, "$2"))
}
