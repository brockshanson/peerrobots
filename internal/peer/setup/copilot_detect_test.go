package setup

import (
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
)

func TestDetectCopilotUsesLookupUntilProbeIsExplicit(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	surface := pluginpkg.Surface{ID: "copilot", Display: "GitHub Copilot CLI", Command: "copilot", VersionArgs: []string{"--version"}, ConfigDirRel: ".copilot"}

	lookups, probes := 0, 0
	env.Probe = false
	env.CopilotLocate = func(func(string) string, func(string) (string, error)) (string, string) {
		lookups++
		return filepath.Join(home, "copilot"), ""
	}
	env.CopilotInspect = func(func(string) string, func(string) (string, error)) (string, string, string) {
		probes++
		return "", "", "must not be called by default detect"
	}
	h := detectHost(env.withDefaults(), home, surface)
	if h.State != StatePresent || h.Version != "not probed" || lookups != 1 || probes != 0 {
		t.Fatalf("default Copilot detection = %+v; lookups=%d probes=%d", h, lookups, probes)
	}

	env.Probe = true
	env.CopilotInspect = func(func(string) string, func(string) (string, error)) (string, string, string) {
		probes++
		return filepath.Join(home, "copilot"), "1.0.121", ""
	}
	h = detectHost(env.withDefaults(), home, surface)
	if h.State != StatePresent || h.Version != "1.0.121" || probes != 1 {
		t.Fatalf("probed Copilot detection = %+v; probes=%d", h, probes)
	}
}
