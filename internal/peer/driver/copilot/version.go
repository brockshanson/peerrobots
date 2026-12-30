package copilot

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

// CopilotVersionMeasured returns the binary version behind this driver's spike.
func CopilotVersionMeasured() string { return copilotVersionMeasured }

func normalizeVersion(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexByte(raw, '\n'); i >= 0 {
		raw = raw[:i]
	}
	for _, word := range strings.Fields(raw) {
		if word = strings.TrimSuffix(word, "."); versionPattern.MatchString(word) {
			return strings.TrimPrefix(word, "v")
		}
	}
	return ""
}

var versionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+([-+.][0-9A-Za-z.+-]+)?$`)

func probeVersion(binary string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Env = envallow.VersionProbe(os.Environ())
	cmd.Dir = envallow.ProbeDir(cmd.Path)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return normalizeVersion(string(out))
}
