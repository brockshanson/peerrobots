//go:build unix

package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestBuildSecretsEnv_HookBashDoesNotSourceBashrc(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash on PATH")
	}
	home := t.TempDir()
	const canary = "PEER_samp0063_BASHRC_CANARY"
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("export "+canary+"=sourced\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := buildSecretsEnv([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "SHLVL=3"})

	var withoutShellLevel []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, "SHLVL=") {
			withoutShellLevel = append(withoutShellLevel, kv)
		}
	}
	if !hookBashSees(t, bash, withoutShellLevel, canary) {
		t.Skipf("control did not fire: %s does not source ~/.bashrc for a non-interactive shell on socket stdin "+
			"with SHLVL unset, so this host cannot show the channel sample0063 closes", bash)
	}
	if hookBashSees(t, bash, env, canary) {
		t.Fatalf("a hook-style bash under buildSecretsEnv's env sourced ~/.bashrc and saw %s; SHLVL=1 should have "+
			"stopped bash's sshd heuristic (forcedShellLevel). env=%v", canary, env)
	}
}

func hookBashSees(t *testing.T, bash string, env []string, name string) bool {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	stdin, peer := os.NewFile(uintptr(fds[0]), "hook-stdin"), os.NewFile(uintptr(fds[1]), "hook-stdin-peer")
	defer stdin.Close()
	defer peer.Close()

	cmd := exec.Command(bash, "-c", "env")
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Dir = t.TempDir()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("bash -c env: %v", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, name+"=") {
			return true
		}
	}
	return false
}

func TestVerifyEnvAllowlist_RequiresForcedShellLevel(t *testing.T) {
	env := buildSecretsEnv([]string{"PATH=/usr/bin", "HOME=/Users/probe"})
	if err := verifyEnvAllowlist(env); err != nil {
		t.Fatalf("verifyEnvAllowlist rejected buildSecretsEnv's own output: %v", err)
	}

	var stripped []string
	for _, kv := range env {
		if kv != forcedShellLevel {
			stripped = append(stripped, kv)
		}
	}
	if err := verifyEnvAllowlist(stripped); err == nil || !strings.Contains(err.Error(), "SHLVL") {
		t.Fatalf("verifyEnvAllowlist accepted an env without %s (err=%v)", forcedShellLevel, err)
	}
	if err := verifyEnvAllowlist(append(stripped, "SHLVL=0")); err == nil {
		t.Fatal("verifyEnvAllowlist accepted SHLVL=0, a value bash's sshd heuristic still fires on")
	}
}
