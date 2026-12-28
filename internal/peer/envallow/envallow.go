// Package envallow builds the per-seat environment allowlists the secrets
// slat rests on. Each seat names its own variables; this
// package adds the ones the host OS needs for any process to start at all,
// and on windows matches names case-insensitively, as windows itself does.
package envallow

import "strings"

// NewSet returns names plus PlatformNames as a lookup set keyed by Key.
func NewSet(names ...string) map[string]bool {
	m := make(map[string]bool, len(names)+len(PlatformNames))
	for _, n := range names {
		m[Key(n)] = true
	}
	for _, n := range PlatformNames {
		m[Key(n)] = true
	}
	return m
}

// Has reports whether name is in set (built by NewSet).
func Has(set map[string]bool, name string) bool {
	return set[Key(name)]
}

// Key is the lookup form of an env var name: upper-cased on windows, where
// Path and PATH are one variable, and unchanged elsewhere.
func Key(name string) string {
	if caseInsensitive {
		return strings.ToUpper(name)
	}
	return name
}
