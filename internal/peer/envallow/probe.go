package envallow

import "strings"

var versionProbeNames = NewSet("PATH", "HOME", "USER", "LOGNAME", "TMPDIR", "TERM", "LANG", "LC_ALL", "LC_CTYPE",
	"CODEX_HOME", "CLAUDE_CONFIG_DIR", "COPILOT_HOME")

func VersionProbe(base []string) []string {
	out := []string{}
	for _, kv := range base {
		if name, _, ok := strings.Cut(kv, "="); ok && Has(versionProbeNames, name) {
			out = append(out, kv)
		}
	}
	return out
}
