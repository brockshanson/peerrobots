package driver

import (
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/role"
)

// WithCaller tells the seat's process which engagement it is, so that a peer
// started from inside it is held to the same limits.
func WithCaller(env []string, e *Engagement) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(name, role.EnvCallerID) || strings.EqualFold(name, role.EnvCallerLimits)
	})
	if e == nil {
		return env
	}
	return append(env, e.Caller.Env()...)
}
