package setup

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

const agyRootCopy = seatpaths.AgyRootCopy

// AgyUncovered reports whether Ubuntu still stops the agy at agyPath, the one peer runs, from sandboxing its commands,
// because the installed profile names no copy or another one. fix is the command that changes that.
func AgyUncovered(e AppArmorEnv, agyPath, peerSetup string) (bool, string) {
	if e.GOOS != "linux" || agyPath == "" {
		return false, ""
	}
	if b, err := os.ReadFile(e.path(restrictSysctl)); err != nil || strings.TrimSpace(string(b)) != "1" {
		return false, ""
	}
	if real, err := filepath.EvalSymlinks(agyPath); err == nil {
		agyPath = real
	}
	installed, _ := os.ReadFile(e.path(filepath.Join(appArmorDir, AppArmorProfileName)))
	if strings.Contains(string(installed), "\nprofile peerrobots-agy "+agyPath+" ") {
		return false, ""
	}
	return true, ShellArg(peerSetup) + " ubuntu"
}

// ShellArg quotes s for a POSIX shell when it holds anything a shell would interpret, so a printed command is safe to paste.
func ShellArg(s string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
