package askseat

import (
	"fmt"
	"strings"
)

// EnvVarFor derives the namespaced model-override env var for a seat:
// uppercase the seat name, replace '-' with '_', and prefix PEER_MODEL_.
// The derivation is mechanical so a new seat needs no code here.
func EnvVarFor(seat string) string {
	suffix := strings.ToUpper(strings.ReplaceAll(seat, "-", "_"))
	return "PEER_MODEL_" + suffix
}

var legacyAliases = map[string][]string{
	"codex":  {"PEER_MODEL", "CODEX_MODEL"},
	"gemini": {"GEMINI_MODEL"},
	"claude": {"PEER_MODEL_CLAUDE_CONSULT", "CLAUDE_MODEL"},
}

// ModelOptions configures one ResolveModel call.
type ModelOptions struct {
	// Seat is the ask seat name (e.g. "codex"). Used to derive the
	// namespaced env var (EnvVarFor) and to look up any legacy aliases.
	Seat string
	// Explicit is a caller-supplied override — the CLI's --model flag or
	// the MCP tool's optional "model" argument. When non-empty it
	// short-circuits everything below: no env var is read and no warning is
	// printed, so an explicit model never trips a hard error over env vars
	// the caller did not ask to reconcile.
	Explicit string
	// Getenv is injected so resolution is testable without mutating the
	// process environment (parallel tests would otherwise race each
	// other's os.Setenv).
	Getenv func(string) string
	// Warn receives the deprecation message when a legacy var resolves the
	// model. Pass nil to discard (tests that don't care).
	Warn func(string)
	// Default is the model when nothing else names one.
	Default string
	// Pick replaces Default. It is only called when nothing else names a
	// model, because it may have to ask the agent for its list.
	Pick func() string
}

// ResolveModel is the shared model resolver for every ask seat. Precedence, highest first:
//
//  1. Explicit (Explicit field) — short-circuits everything else.
//  2. The namespaced env var PEER_MODEL_<SEAT> (EnvVarFor).
//  3. Legacy alias(es) for the seat (legacyAliases) — the alias that resolves
//     the model warns once on stderr via Warn, and aliases are CHAINED: if
//     more than one legacy var is set for a seat, disagreement between them
//     is also a hard error, using the more-authoritative one's name in the
//     message.
//  4. Default.
//
// A namespaced var and a legacy var that are both set and disagree is a
// hard error: the namespaced var is authoritative, but silently overriding
// a legacy value the caller may still rely on would hide the conflict.
func ResolveModel(opts ModelOptions) (string, error) {
	if opts.Explicit != "" {
		return opts.Explicit, nil
	}

	namespacedVar := EnvVarFor(opts.Seat)
	namespacedVal := opts.Getenv(namespacedVar)

	var legacyVal, legacyVar string
	for _, name := range legacyAliases[opts.Seat] {
		v := opts.Getenv(name)
		if v == "" {
			continue
		}
		switch {
		case legacyVal == "":
			legacyVal, legacyVar = v, name
		case v != legacyVal:
			return "", fmt.Errorf(
				"peer: %s=%q and %s=%q disagree; set %s and remove the others",
				legacyVar, legacyVal, name, v, namespacedVar,
			)
		}
	}

	switch {
	case namespacedVal != "" && legacyVal != "" && namespacedVal != legacyVal:
		return "", fmt.Errorf(
			"peer: %s=%q and %s=%q disagree; keep %s and unset %s",
			namespacedVar, namespacedVal, legacyVar, legacyVal, namespacedVar, legacyVar,
		)
	case namespacedVal != "":
		return namespacedVal, nil
	case legacyVal != "":
		if opts.Warn != nil {
			opts.Warn(fmt.Sprintf("peer: %s is deprecated; set %s instead", legacyVar, namespacedVar))
		}
		return legacyVal, nil
	case opts.Pick != nil:
		return opts.Pick(), nil
	default:
		return opts.Default, nil
	}
}
