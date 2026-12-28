package gemini

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func TestScopedHomeEnv_DropsForgedLoaderVariables(t *testing.T) {
	sh, err := newScopedHome(fenceReadOnly, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("newScopedHome: %v", err)
	}
	defer sh.Close()
	env := sh.Env(envallowtest.Environ("PATH=/usr/bin", "HOME=/h"))
	if got := envallowtest.Leaks(env); len(got) > 0 {
		t.Fatalf("spawned env carried forged variables: %v", got)
	}
	if v := verifyEnvAllowlist(env); !v.Verified {
		t.Fatalf("verifyEnvAllowlist: %s", v.Reason)
	}
}

func TestSecretsAllowlist_AdmitsNoLoaderPrefix(t *testing.T) {
	for _, name := range secretsAllowlist {
		if envallowtest.LoaderPrefixed(name) {
			t.Fatalf("allowlist admits loader variable %q", name)
		}
	}
}
