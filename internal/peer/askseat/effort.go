package askseat

import (
	"fmt"
	"regexp"
	"strings"
)

// CodexEffortEnvVar is the env var overriding the codex seat's reasoning
// effort, mirroring PEER_MODEL_CODEX for model overrides
// (EnvVarFor("codex")). Effort is codex-only — no other seat exposes an
// equivalent knob — so unlike EnvVarFor there is exactly one fixed name,
// not one derived per seat.
const CodexEffortEnvVar = "PEER_EFFORT_CODEX"

var effortPattern = regexp.MustCompile(`^[a-z0-9_-]+$`)

// ValidateEffort rejects an empty/whitespace-only level or one with
// characters outside [a-z0-9_-]. It never checks the value against a fixed
// list of known levels: codex's reasoning levels vary by model and change
// faster than this repo can track an enum.
func ValidateEffort(level string) error {
	trimmed := strings.TrimSpace(level)
	if trimmed == "" {
		return fmt.Errorf("--effort requires a non-empty value")
	}
	if !effortPattern.MatchString(trimmed) {
		return fmt.Errorf("--effort %q: only lowercase letters, digits, '_', and '-' are allowed", level)
	}
	return nil
}

// ResolveEffort resolves the codex reasoning-effort override. Precedence,
// highest first:
//
//  1. explicit (the CLI --effort flag or the MCP tool's "effort" argument) —
//     short-circuits the env read, mirroring ResolveModel's Explicit field.
//  2. $PEER_EFFORT_CODEX.
//  3. def (the driver's own default, codexdriver.DefaultEffort).
//
// Unlike ResolveModel there is no legacy-alias chain to reconcile: effort
// has no deprecated predecessor var. Both explicit and env values are
// validated by ValidateEffort before being returned.
func ResolveEffort(explicit string, getenv func(string) string, def string) (string, error) {
	if explicit != "" {
		if err := ValidateEffort(explicit); err != nil {
			return "", fmt.Errorf("peer: %w", err)
		}
		return strings.TrimSpace(explicit), nil
	}
	if v := getenv(CodexEffortEnvVar); v != "" {
		if err := ValidateEffort(v); err != nil {
			return "", fmt.Errorf("peer: %s=%q: %w", CodexEffortEnvVar, v, err)
		}
		return strings.TrimSpace(v), nil
	}
	return def, nil
}
