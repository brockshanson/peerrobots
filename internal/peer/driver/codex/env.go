package codex

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

var secretsAllowlist = []string{
	"PATH",
	"HOME",
	"CODEX_HOME",
	"TMPDIR",
	"GOCACHE",
	"GOTMPDIR",
	"TMPPREFIX",
	"CODEX_MANAGED_PACKAGE_ROOT",
	"CODEX_MANAGED_BY_NPM",
	"CODEX_MANAGED_BY_BUN",
	"CODEX_MANAGED_BY_PNPM",
	"CODEX_MANAGED_BY_VITE_PLUS",
	"TERM",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"BROWSER",
}

// envallow adds the variables the host OS itself needs (windows:
// SystemRoot, the profile dirs, TEMP, PATHEXT, ...) and matches names
// case-insensitively on windows, where the env spells it Path.
var secretsAllowlistSet = envallow.NewSet(secretsAllowlist...)

var workspaceForcedEnv = map[string]bool{
	envallow.Key("GOCACHE"):                    true,
	envallow.Key("GOTMPDIR"):                   true,
	envallow.Key("TMPPREFIX"):                  true,
	envallow.Key("CODEX_MANAGED_PACKAGE_ROOT"): true,
	envallow.Key("CODEX_MANAGED_BY_NPM"):       true,
	envallow.Key("CODEX_MANAGED_BY_BUN"):       true,
	envallow.Key("CODEX_MANAGED_BY_PNPM"):      true,
	envallow.Key("CODEX_MANAGED_BY_VITE_PLUS"): true,
}

// Env returns the codex subprocess environment built from base: only the
// variable NAMES in secretsAllowlist survive; every other variable in
// base — API keys, OAuth tokens, SSH_AUTH_SOCK, cloud credentials, and any
// other ambient secret the calling shell happens to carry — is dropped
// before exec ever sees it. GOCACHE, GOTMPDIR and TMPPREFIX are allowlisted
// only for verification after prepareWorkspaceTmpEnv supplies driver-authored
// paths; inherited values for any of them are deliberately dropped.
// CODEX_MANAGED_* names are likewise allowlisted only to verify the markers
// SpawnEnv authors after it reads Peer’s parent environment; inherited values
// never reach the child.
//
// verifyEnvAllowlist re-checks the result below at spawn, so the claim is
// verified, not merely intended here.
func Env(base []string) []string {
	out := make([]string, 0, len(secretsAllowlist))
	for _, kv := range base {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if envallow.Has(secretsAllowlistSet, name) && !envallow.Has(workspaceForcedEnv, name) {
			out = append(out, kv)
		}
	}
	return out
}

func scopedEnv(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	key := envallow.Key(name)
	for _, kv := range env {
		actual, _, ok := strings.Cut(kv, "=")
		if ok && envallow.Key(actual) == key {
			continue
		}
		out = append(out, kv)
	}
	return append(out, name+"="+value)
}

func ScopedEnv(base []string, codexHome string) []string {
	return scopedEnv(Env(base), "CODEX_HOME", codexHome)
}

type envVerdict struct {
	OK     bool
	Reason string
}

func verifyEnvAllowlist(env []string) envVerdict {
	return verifyEnvAllowlistForPlatform(env, runtime.GOOS)
}

func verifyEnvAllowlistForPlatform(env []string, platform string) envVerdict {
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			return envVerdict{Reason: fmt.Sprintf("subprocess env carries a malformed entry %q with no '='", kv)}
		}
		if !envallow.Has(secretsAllowlistSet, name) {
			return envVerdict{Reason: fmt.Sprintf(
				"subprocess env carries %q, which is outside the secrets allowlist; "+
					"the driver's own env construction leaked a variable it should have dropped", name)}
		}
		if strings.EqualFold(name, "BROWSER") && !signin.IsBrowserNoop(name, strings.TrimPrefix(kv, name+"="), platform) {
			return envVerdict{Reason: "subprocess BROWSER must be peer's Linux no-op"}
		}
	}
	return envVerdict{OK: true}
}
