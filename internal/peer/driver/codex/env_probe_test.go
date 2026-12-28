package codex

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func runCodexSandboxWithEnv(t *testing.T, env []string, shellCmd string) (output string, sentinelOK bool) {
	t.Helper()
	requireRealSeatBinaries(t, "sandbox environment probe")
	args := []string{"sandbox", "-c", "sandbox_mode=read-only", "--", "/bin/sh", "-c", shellCmd + "; echo PROBE_RC=$?"}
	cmd := exec.Command("codex", args...)
	cmd.Env = env
	out, _ := cmd.CombinedOutput() // exit status of `codex sandbox` itself is not the signal; the sentinel is
	if !probeRCPattern.Match(out) {
		return string(out), false
	}
	return string(out), true
}

func TestCodexEnvAllowlistRejectsCanaryWithoutSeat(t *testing.T) {
	got := Env([]string{"PATH=/bin", "PEER_samp0084_CANARY=must-not-cross"})
	if len(got) != 1 || got[0] != "PATH=/bin" {
		t.Fatalf("Env leaked or lost a variable: %q", got)
	}
}

func TestCodexFence_Secrets_EnvIsAllowlisted(t *testing.T) {
	requireUnfencedCodexSandbox(t)

	const canaryName = "PEER_samp0084_CANARY"
	const canaryValue = "leak-should-not-survive"
	canary := canaryName + "=" + canaryValue

	base := append(append([]string{}, os.Environ()...), canary)

	shellCmd := fmt.Sprintf(
		`if env | grep -q '^%s='; then echo CANARY:FOUND; else echo CANARY:ABSENT; fi; `+
			`if env | grep -q '^PATH='; then echo PATH:PRESENT; else echo PATH:MISSING; fi`,
		canaryName)

	controlOut, ok := runCodexSandboxWithEnv(t, base, shellCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel) for the control leg — hard failure, not a skip: codex sandbox itself may be broken\n%s", controlOut)
	}
	if !strings.Contains(controlOut, "CANARY:FOUND") {
		t.Skipf("control leg (raw, unfiltered env, same --sandbox as the measurement leg) did not see its own canary — "+
			"the sandbox itself, not this driver's allowlist, would be the explanation for any deny seen below, and "+
			"the assertion would be vacuous; control output:\n%s", controlOut)
	}

	shipped := Env(base)
	if v := verifyEnvAllowlist(shipped); !v.OK {
		t.Fatalf("Env's own output failed verifyEnvAllowlist, which should be impossible by construction: %s", v.Reason)
	}
	shippedOut, ok := runCodexSandboxWithEnv(t, shipped, shellCmd)
	if !ok {
		t.Fatalf("probe harness did not run at all (no PROBE_RC sentinel) for the shipped leg\n%s", shippedOut)
	}
	if strings.Contains(shippedOut, "CANARY:FOUND") {
		t.Fatalf("the shipped, allowlist-filtered env still let the sandboxed shell see the canary — the secrets allowlist is not doing its job:\n%s", shippedOut)
	}
	if !strings.Contains(shippedOut, "CANARY:ABSENT") {
		t.Fatalf("shipped leg produced neither CANARY:FOUND nor CANARY:ABSENT — sentinel logic itself is broken:\n%s", shippedOut)
	}
	if !strings.Contains(shippedOut, "PATH:PRESENT") {
		t.Fatalf("shipped leg's PATH was missing — the allowlist is over-filtering and a real seat could not have functioned:\n%s", shippedOut)
	}

	t.Logf("secrets/control(rawEnv, sandboxed): response:\n%s", indentLines(controlOut))
	t.Logf("secrets/measure(shipped allowlist): response:\n%s", indentLines(shippedOut))
}

func indentLines(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "    " + l
	}
	return strings.Join(lines, "\n")
}
