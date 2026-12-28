package claude

import "strings"

// DefaultModel matches claude-consult.sh's own default: opus, for maximum
// reasoning capability on a peer-review seat.
//
// Model resolution itself (env precedence, the CLAUDE_MODEL and
// PEER_MODEL_CLAUDE_CONSULT deprecation aliases -> PEER_MODEL_CLAUDE, the
// --model flag) lives in the one shared resolver,
// internal/peer/askseat.ResolveModel — this driver package does not
// implement its own ResolveModel; this seat has the same PEER_MODEL-style
// authority every other seat has.
const DefaultModel = "opus"

// ModelMatches reports whether observed plausibly satisfies requested, using
// claude-consult.sh's own verification rule: requested may be an alias
// ("opus"); observed is always a full id. A case-insensitive substring match
// accepts alias-to-family resolution (opus -> claude-opus-4-5-...) while
// still catching cross-family downgrades (haiku -> claude-sonnet-4-6,
// reproduced live 2026-08-06 against claude CLI 2.1.223: `--model haiku`
// silently ran claude-sonnet-4-6, exit 0, no warning — the exact footgun
// this check exists to catch).
func ModelMatches(requested, observed string) bool {
	if requested == "" || observed == "" {
		return false
	}
	return strings.Contains(strings.ToLower(observed), strings.ToLower(requested))
}

func baseModelID(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.Index(s, "["); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "-"); i >= 0 {
		if tail := s[i+1:]; len(tail) == 8 && strings.Trim(tail, "0123456789") == "" {
			s = s[:i]
		}
	}
	return s
}

// SessionModelSwitched compares the model a session started on, which
// claude's system/init record names (SessionModel, e.g.
// "claude-opus-5-6[1m]"), with the model that answered, which its assistant
// message names (e.g. a dated snapshot "claude-haiku-4-5-20251001") — hence
// baseModelID, which reduces both forms to the model itself before they are
// compared.
//
// ModelMatches cannot stand in for this check: the request may be an alias,
// so its substring rule accepts claude-opus-5 as an answer to "opus" even
// when the session started on claude-opus-5-6 and a mid-run fallback moved
// it (docs/reference/model-release-playbook.md).
func SessionModelSwitched(sessionModel, answered string) bool {
	if sessionModel == "" || answered == "" {
		return false
	}
	return baseModelID(sessionModel) != baseModelID(answered)
}
