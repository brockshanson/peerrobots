package pluginpkg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmitHooks_WindowsExecForm(t *testing.T) {
	payload := repoPayloadDir(t)
	type hook struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Timeout int      `json:"timeout"`
	}
	emitted := func(goos string) (hook, map[string]json.RawMessage) {
		out := t.TempDir()
		if _, err := Emit(payload, "claude", out, WithGOOS(goos)); err != nil {
			t.Fatalf("Emit(goos=%s): %v", goos, err)
		}
		raw, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(Layouts["claude"].HooksConfigPath)))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Hooks map[string][]struct {
				Hooks []map[string]json.RawMessage `json:"hooks"`
			} `json:"hooks"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		groups := doc.Hooks["SessionStart"]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Fatalf("goos=%s: want one SessionStart hook, got %+v", goos, groups)
		}
		keys := groups[0].Hooks[0]
		var h hook
		b, _ := json.Marshal(keys)
		if err := json.Unmarshal(b, &h); err != nil {
			t.Fatal(err)
		}
		return h, keys
	}

	win, winRaw := emitted("windows")
	if win.Command != "peer" || strings.Join(win.Args, " ") != "status --session-hook" {
		t.Errorf("windows hook = %q %q, want exec form peer [status --session-hook]", win.Command, win.Args)
	}
	if win.Timeout != 5 {
		t.Errorf("windows hook lost its timeout: %d", win.Timeout)
	}
	for _, goos := range []string{"darwin", "linux"} {
		h, raw := emitted(goos)
		if h.Command != "${CLAUDE_PLUGIN_ROOT}/scripts/session-reconcile.sh" || h.Args != nil {
			t.Errorf("%s hook = %q %q, want the unchanged shell-form script and no args", goos, h.Command, h.Args)
		}
		if _, leaked := raw[payloadWindowsExecKey]; leaked {
			t.Errorf("%s: payload key %q leaked into the emitted hooks", goos, payloadWindowsExecKey)
		}
	}
	if _, leaked := winRaw[payloadWindowsExecKey]; leaked {
		t.Errorf("windows: payload key %q leaked into the emitted hooks", payloadWindowsExecKey)
	}
}
