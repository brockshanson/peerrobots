//go:build windows

package codex

import (
	"strings"
	"testing"
)

// TestEnv_WindowsKeepsPathAndSystemDropsCanary: windows spells the variable Path, and a CLI started
// without SystemRoot or USERPROFILE cannot run, while a secret outside the list still drops.
func TestEnv_WindowsKeepsPathAndSystemDropsCanary(t *testing.T) {
	env := Env([]string{`Path=C:\bin`, `SystemRoot=C:\Windows`, `USERPROFILE=C:\Users\x`, `TEMP=C:\Temp`, `TMP=C:\Temp`, "PEER_CANARY_SECRET=leak"})
	joined := strings.Join(env, "\n")
	for _, want := range []string{`Path=C:\bin`, `SystemRoot=C:\Windows`, `USERPROFILE=C:\Users\x`, `TEMP=C:\Temp`, `TMP=C:\Temp`} {
		if !strings.Contains(joined, want) {
			t.Errorf("Env dropped %q: %q", want, env)
		}
	}
	if strings.Contains(joined, "PEER_CANARY_SECRET") {
		t.Errorf("Env kept the canary: %q", env)
	}
	if v := verifyEnvAllowlist(env); !v.OK {
		t.Errorf("verifyEnvAllowlist rejected its own output: %s", v.Reason)
	}
}
