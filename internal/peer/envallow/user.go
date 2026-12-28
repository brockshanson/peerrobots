package envallow

import (
	"errors"
	"os/user"
	"strings"
)

// ErrUserUnknown means neither USER nor the process uid named an account.
var ErrUserUnknown = errors.New("cannot determine user (USER unset)")

// CurrentUser is the uid lookup LoginUser falls back to; a var so tests can
// simulate a host where it fails.
var CurrentUser = func() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// LoginUser returns the login name a seat CLI should see as USER: the
// caller's USER when set, else the account the process uid maps to. On
// darwin the claude CLI looks its keychain login up under USER, so a
// scrubbed environment (env -i, an MCP host's explicit env block, CI)
// otherwise reads as signed out.
func LoginUser(getenv func(string) string) (string, error) {
	if u := getenv("USER"); u != "" {
		return u, nil
	}
	u, err := CurrentUser()
	if err != nil || u == "" {
		return "", ErrUserUnknown
	}
	// A domain-qualified name (DOMAIN\user) is not a POSIX login name.
	if i := strings.LastIndexByte(u, '\\'); i >= 0 {
		u = u[i+1:]
	}
	return u, nil
}

// WithUser returns env with USER filled from LoginUser when env carries no
// non-empty USER. env is not modified; a failed lookup returns it as is.
func WithUser(env []string) []string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "USER="); ok && v != "" {
			return env
		}
	}
	u, err := LoginUser(func(string) string { return "" })
	if err != nil {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "USER=") {
			out = append(out, kv)
		}
	}
	return append(out, "USER="+u)
}
