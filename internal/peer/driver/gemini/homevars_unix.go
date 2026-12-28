//go:build !windows

package gemini

// homeRedirectVars are the variables that point agy at the scoped HOME.
// agy resolves its config dir from HOME here (measured on darwin; the
// whole scoped-HOME mechanism rests on it).
var homeRedirectVars = []string{"HOME"}
