//go:build windows

package gemini

import (
	"strings"
	"testing"
)

func TestScopedEnv_WindowsKeepsPathAndSystemDropsCanary(t *testing.T) {
	sh := &scopedHome{Root: `C:\scoped`}
	env := sh.Env([]string{`Path=C:\bin`, `SystemRoot=C:\Windows`, `USERPROFILE=C:\Users\real`, "PEER_CANARY_SECRET=leak"})
	joined := strings.Join(env, "\n")
	for _, want := range []string{`Path=C:\bin`, `SystemRoot=C:\Windows`, `USERPROFILE=C:\scoped`} {
		if !strings.Contains(joined, want) {
			t.Errorf("Env missing %q: %q", want, env)
		}
	}
	for _, bad := range []string{"PEER_CANARY_SECRET", `USERPROFILE=C:\Users\real`} {
		if strings.Contains(joined, bad) {
			t.Errorf("Env kept %q: %q", bad, env)
		}
	}
	if v := verifyEnvAllowlist(env); !v.Verified {
		t.Errorf("verifyEnvAllowlist rejected its own output: %s", v.Reason)
	}
}

func TestScopedEnv_WindowsTempPointsIntoScopedHome(t *testing.T) {
	root := t.TempDir()
	sh := &scopedHome{Root: root}
	if err := sh.setWindowsTempDir("windows"); err != nil {
		t.Fatal(err)
	}
	env := sh.Env([]string{`Path=C:\bin`, `TEMP=C:\Users\real\AppData\Local\Temp`, `tmp=C:\Users\real\AppData\Local\Temp`})
	if v := verifyWindowsTempDir(env, sh, "windows"); !v.Verified {
		t.Fatalf("scoped env failed its own temp check: %s (env %q)", v.Reason, env)
	}
	if v := verifyEnvAllowlist(env); !v.Verified {
		t.Fatalf("allowlist: %s", v.Reason)
	}
	leaky := append(env, `TEMP=C:\Users\real\AppData\Local\Temp`)
	if v := verifyWindowsTempDir(leaky, sh, "windows"); v.Verified {
		t.Fatal("a second TEMP pointing at the real temp dir must fail verification")
	}
}
