package envallow

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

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

// ProbeDir keeps a check that runs outside every sandbox out of the project, whose files can make a version manager's stand-in run another program.
func ProbeDir(program string) string {
	if found, err := exec.LookPath(program); err == nil {
		program = found
	}
	if runtime.GOOS == "windows" || !filepath.IsAbs(program) {
		return ""
	}
	return "/"
}
