// Package envallowtest holds the forged caller variables every seat and
// judge env test sets: loader hooks that run code inside the child before
// its own main, plus one ambient secret.
package envallowtest

import "strings"

// Forged maps each forged name to a value no real env carries.
var Forged = map[string]string{
	"NODE_OPTIONS":          "--require=/forged/node-options.js",
	"NODE_PATH":             "/forged/node_path",
	"LD_PRELOAD":            "/forged/ld_preload.so",
	"LD_LIBRARY_PATH":       "/forged/ld_library_path",
	"LD_AUDIT":              "/forged/ld_audit.so",
	"DYLD_INSERT_LIBRARIES": "/forged/dyld_insert.dylib",
	"DYLD_LIBRARY_PATH":     "/forged/dyld_library_path",
	"PYTHONPATH":            "/forged/pythonpath",
	"PYTHONSTARTUP":         "/forged/pythonstartup.py",
	"ANTHROPIC_API_KEY":     "forged-ambient-secret",
}

// Environ returns base with every Forged entry appended.
func Environ(base ...string) []string {
	out := append([]string{}, base...)
	for k, v := range Forged {
		out = append(out, k+"="+v)
	}
	return out
}

// Leaks returns the forged names env still carries, matched by name or by
// value so a renamed passthrough is caught too.
func Leaks(env []string) []string {
	var got []string
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		for k, v := range Forged {
			if name == k || strings.Contains(value, v) {
				got = append(got, kv)
				break
			}
		}
	}
	return got
}

// LoaderPrefixed reports whether name is a dynamic-loader variable, which no
// allowlist may ever admit.
func LoaderPrefixed(name string) bool {
	u := strings.ToUpper(name)
	return strings.HasPrefix(u, "LD_") || strings.HasPrefix(u, "DYLD_")
}
