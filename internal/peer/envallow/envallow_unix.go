//go:build !windows

package envallow

const caseInsensitive = false

// PlatformNames is empty on unix: each seat's own list already carries what
// a unix process needs (PATH, HOME, TMPDIR, locale).
var PlatformNames []string
