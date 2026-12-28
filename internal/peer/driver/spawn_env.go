package driver

import (
	"fmt"
	"strings"
)

// SpawnEnvFinalizer is the last environment boundary before a seat or doctor
// subprocess starts. Drivers retain it as an unexported test seam, but every
// production instance uses FinalizeSpawnEnv.
type SpawnEnvFinalizer func(SeatID, []string) ([]string, error)

// SecretEnvError means a driver handed the final spawn boundary a credential
// name. Values are never retained or reported.
type SecretEnvError struct {
	Seat  SeatID
	Names []string
}

func (e *SecretEnvError) Error() string {
	return fmt.Sprintf("%s: refusing spawn because final environment carried credential-shaped variable(s): %s", e.Seat, strings.Join(e.Names, ", "))
}

var fixedCredentialEnvNames = map[string]struct{}{
	"ANTHROPIC_API_KEY":              {},
	"CLAUDE_CODE_OAUTH_TOKEN":        {},
	"ANTHROPIC_AUTH_TOKEN":           {},
	"OPENAI_API_KEY":                 {},
	"CODEX_API_KEY":                  {},
	"GEMINI_API_KEY":                 {},
	"GH_TOKEN":                       {},
	"GITHUB_TOKEN":                   {},
	"COPILOT_GITHUB_TOKEN":           {},
	"GOOGLE_APPLICATION_CREDENTIALS": {},
}

// FinalizeSpawnEnv removes credential-shaped names from env. A removal is a
// driver bug, not a recoverable cleanup: callers must return the typed error
// and must not execute the child. The returned scrubbed slice makes the
// boundary safe for diagnostic callers without exposing discarded values.
func FinalizeSpawnEnv(seat SeatID, env []string) ([]string, error) {
	clean := make([]string, 0, len(env))
	var removed []string
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if ok && credentialEnvName(name) && !spawnEnvException(seat, name) {
			removed = append(removed, name)
			continue
		}
		clean = append(clean, entry)
	}
	if len(removed) > 0 {
		return clean, &SecretEnvError{Seat: seat, Names: removed}
	}
	return env, nil
}

func spawnEnvException(seat SeatID, name string) bool {
	_, ok := spawnEnvExceptions[seat][strings.ToUpper(name)]
	return ok
}

func credentialEnvName(name string) bool {
	name = strings.ToUpper(name)
	if _, ok := fixedCredentialEnvNames[name]; ok {
		return true
	}
	if strings.HasPrefix(name, "AWS_") {
		return true
	}
	for _, suffix := range []string{"_API_KEY", "_TOKEN", "_SECRET", "_PASSWORD", "_CREDENTIALS"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}
