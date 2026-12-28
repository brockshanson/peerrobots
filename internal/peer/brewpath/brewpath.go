// Package brewpath turns a path inside a Homebrew keg into the keg's
// version-independent opt path.
//
// A Homebrew install puts peer at <prefix>/Cellar/peer/<version>/bin/peer
// and links <prefix>/opt/peer -> ../Cellar/peer/<version>. On Linux,
// os.Executable reads /proc/self/exe and so returns the Cellar path, and
// `brew upgrade` deletes the old keg at once. A command written into an
// MCP host config from that path stops working on the next upgrade; the
// opt path keeps working.
package brewpath

import (
	"os"
	"path/filepath"
	"strings"
)

// Stable returns the opt-path form of p when p lies inside a Homebrew keg
// (<prefix>/Cellar/<formula>/<version>/<rest>) and <prefix>/opt/<formula>/<rest>
// is the same file. Otherwise it returns p unchanged, so a non-Homebrew
// install, an unlinked keg, or an opt link that points at another version
// never changes what the caller would have used.
func Stable(p string) string {
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) {
		return p
	}
	sep := string(filepath.Separator)
	marker := sep + "Cellar" + sep
	i := strings.LastIndex(clean, marker)
	if i < 0 {
		return p
	}
	parts := strings.SplitN(clean[i+len(marker):], sep, 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return p
	}
	prefix := clean[:i]
	if prefix == "" {
		prefix = sep
	}
	opt := filepath.Join(prefix, "opt", parts[0], parts[2])
	want, err := os.Stat(clean)
	if err != nil {
		return p
	}
	got, err := os.Stat(opt)
	if err != nil || !os.SameFile(want, got) {
		return p
	}
	return opt
}
