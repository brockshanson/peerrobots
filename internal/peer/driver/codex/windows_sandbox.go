package codex

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// A line-level read rather than a TOML parser: the key is a single quoted
// string in one table, and a value this function cannot read falls through
// to "", the honest answer.
func windowsSandboxMode(platform, codexHome string) string {
	if platform == "" {
		platform = runtime.GOOS
	}
	if platform != "windows" || codexHome == "" {
		return ""
	}
	f, err := os.Open(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return ""
	}
	defer f.Close()
	inWindows := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			inWindows = line == "[windows]"
			continue
		}
		if !inWindows {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "sandbox" {
			continue
		}
		val = strings.TrimSpace(val)
		if i := strings.Index(val, "#"); i >= 0 {
			val = strings.TrimSpace(val[:i])
		}
		return strings.Trim(val, `"'`)
	}
	return ""
}

// WindowsSandboxMode is windowsSandboxMode for this host, for peer-setup's
// report: "unelevated", "elevated", or "" when codex has not recorded a
// mode or this is not windows.
func WindowsSandboxMode(codexHome string) string {
	return windowsSandboxMode(runtime.GOOS, codexHome)
}
