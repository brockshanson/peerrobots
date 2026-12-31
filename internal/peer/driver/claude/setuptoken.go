package claude

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

const (
	setupTokenName = "CLAUDE_CODE_OAUTH_TOKEN"

	configLogin     = "claude_config_login"
	setupTokenLogin = "env_oauth_token"

	madeUpToken = "sk-ant-oat01-made-up-for-peers-own-check"

	ignoredToken = "peer ignored " + setupTokenName + " because its value is not a whole token from `claude setup-token`. It may be an API key, or have a space, a quote or a line break in it"

	SetupTokenUsed = "Claude signs in with " + setupTokenName + ", even if you also ran `claude auth login`"

	setupTokenRejected = "Claude signed in with " + setupTokenName + ", which Anthropic refused. Make a new one with `claude setup-token`, or unset it to use `claude auth login`"
)

var wholeToken = regexp.MustCompile(`^sk-ant-oat[0-9A-Za-z_-]{16,}$`)

func setupToken(kv string) (string, bool) {
	name, value, _ := strings.Cut(kv, "=")
	value = strings.TrimSpace(value)
	return value, envallow.Key(name) == setupTokenName && value != ""
}

func passes(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	value, _ := setupToken(kv)
	return envallow.Key(name) != setupTokenName || wholeToken.MatchString(value)
}

func sentToken(env []string) string {
	for _, kv := range env {
		if value, set := setupToken(kv); set && passes(kv) {
			return value
		}
	}
	return ""
}

func UsesSetupToken(base []string) bool { return sentToken(base) != "" }

func IgnoredSetupToken(base []string) string {
	if slices.ContainsFunc(base, func(kv string) bool { _, set := setupToken(kv); return set && !passes(kv) }) {
		return ignoredToken
	}
	return ""
}

func HideSetupToken(out []byte, env []string) []byte { return hideToken(out, sentToken(env)) }

func withMadeUpToken(env []string) []string {
	env = slices.Clone(env)
	for i, kv := range env {
		if _, set := setupToken(kv); set {
			env[i] = setupTokenName + "=" + madeUpToken
		}
	}
	return env
}

func hideToken(out []byte, token string) []byte {
	if token == "" {
		return bytes.Clone(out)
	}
	return bytes.ReplaceAll(out, []byte(token), []byte("[REDACTED]"))
}
