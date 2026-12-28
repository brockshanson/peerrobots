//go:build windows

package claude

import (
	"strings"
	"testing"
)

func TestBuildSecretsEnv_WindowsKeepsPathAndSystemDropsCanary(t *testing.T) {
	env := buildSecretsEnv([]string{`Path=C:\bin`, `SystemRoot=C:\Windows`, `APPDATA=C:\Users\x\AppData\Roaming`, "PEER_CANARY_SECRET=leak"})
	joined := strings.Join(env, "\n")
	for _, want := range []string{`Path=C:\bin`, `SystemRoot=C:\Windows`, `APPDATA=C:\Users\x\AppData\Roaming`} {
		if !strings.Contains(joined, want) {
			t.Errorf("buildSecretsEnv dropped %q: %q", want, env)
		}
	}
	if strings.Contains(joined, "PEER_CANARY_SECRET") {
		t.Errorf("buildSecretsEnv kept the canary: %q", env)
	}
	if err := verifyEnvAllowlist(env); err != nil {
		t.Errorf("verifyEnvAllowlist rejected its own output: %v", err)
	}
}
