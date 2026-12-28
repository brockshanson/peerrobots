package claude

import (
	"sort"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

func TestBuildSecretsEnv_DropsUnlistedVariables(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/Users/probe",
		"CLAUDE_CONFIG_DIR=/Users/probe/.claude-alt",
		"TMPDIR=/tmp/probe",
		"TERM=xterm-256color",
		"LANG=en_US.UTF-8",
		"LC_ALL=en_US.UTF-8",
		"LC_CTYPE=en_US.UTF-8",
		"SHLVL=4",
		"ANTHROPIC_API_KEY=sk-ant-should-not-survive",
		"OPENAI_API_KEY=sk-should-not-survive",
		"SSH_AUTH_SOCK=/tmp/ssh-agent.sock",
		"AWS_SECRET_ACCESS_KEY=leak",
		"UNRELATED_APP_HANDLE=lane-sample0046",
		"BEADS_DOLT_PORT=3308",
		"CLAUDE_CODE_MESSAGING_TOKEN=deadbeefshouldnotsurvive",
		"CLAUDE_CODE_SESSION_ID=should-not-survive-either",
		"malformed-entry-no-equals",
	}

	got := buildSecretsEnv(base)

	want := map[string]string{
		"PATH":              "/usr/bin:/bin",
		"HOME":              "/Users/probe",
		"CLAUDE_CONFIG_DIR": "/Users/probe/.claude-alt",
		"TMPDIR":            "/tmp/probe",
		"TERM":              "xterm-256color",
		"LANG":              "en_US.UTF-8",
		"LC_ALL":            "en_US.UTF-8",
		"LC_CTYPE":          "en_US.UTF-8",
		"SHLVL":             "1",
	}
	gotSet := make(map[string]string, len(got))
	for _, kv := range got {
		name, val, _ := strings.Cut(kv, "=")
		gotSet[name] = val
	}
	if len(gotSet) != len(want) {
		var names []string
		for _, kv := range got {
			name, _, _ := strings.Cut(kv, "=")
			names = append(names, name)
		}
		sort.Strings(names)
		t.Fatalf("buildSecretsEnv returned %d variables %v, want exactly the allowlist plus SHLVL (%d)", len(gotSet), names, len(want))
	}
	for name, val := range want {
		if gotSet[name] != val {
			t.Fatalf("buildSecretsEnv dropped or mangled allowlisted %s: got %q, want %q", name, gotSet[name], val)
		}
	}

	deny := []string{
		"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "SSH_AUTH_SOCK", "AWS_SECRET_ACCESS_KEY",
		"UNRELATED_APP_HANDLE", "BEADS_DOLT_PORT", "CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_SESSION_ID",
	}
	for _, name := range deny {
		if _, leaked := gotSet[name]; leaked {
			t.Fatalf("buildSecretsEnv leaked %s=%q; the secrets allowlist should have dropped it", name, gotSet[name])
		}
	}

	if err := verifyEnvAllowlist(got); err != nil {
		t.Fatalf("verifyEnvAllowlist rejected buildSecretsEnv's own output: %v", err)
	}

}

func TestVerifyEnvAllowlist_CatchesALeakBuildSecretsEnvWouldNeverProduce(t *testing.T) {
	leaked := append([]string{}, buildSecretsEnv([]string{
		"PATH=/usr/bin", "HOME=/Users/probe", "TERM=xterm",
	})...)
	leaked = append(leaked, "ANTHROPIC_API_KEY=sk-ant-should-be-caught")

	err := verifyEnvAllowlist(leaked)
	if err == nil {
		t.Fatal("verifyEnvAllowlist accepted a slice carrying ANTHROPIC_API_KEY outside the allowlist — the gate does not gate")
	}
	if !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("verifyEnvAllowlist's error %q does not name the offending variable", err.Error())
	}

	if err := verifyEnvAllowlist([]string{"malformed-no-equals"}); err == nil {
		t.Fatal("verifyEnvAllowlist accepted an entry with no '=' — a malformed entry should never be silently allowed")
	}
}

func TestSecretsVerdict_RehearsalMatchesInvokeConstruction(t *testing.T) {
	fakeEnviron := func() []string {
		return []string{"PATH=/usr/bin", "HOME=/Users/probe", "ANTHROPIC_API_KEY=sk-should-not-reach-rehearsal-or-spawn"}
	}
	d := New(Config{Environ: fakeEnviron})

	v := d.secretsVerdict()
	if !v.Verified {
		t.Fatalf("secretsVerdict on a clean allowlisted construction reported unverified: %s", v.Reason)
	}

	spawnEnv := buildSecretsEnv(d.environ())
	for _, kv := range spawnEnv {
		if strings.HasPrefix(kv, "ANTHROPIC_API_KEY=") {
			t.Fatalf("the exact construction Invoke/Resume use leaked ANTHROPIC_API_KEY: %v", spawnEnv)
		}
	}
}

func TestSpawnEnv_DerivesUserWhenUnset(t *testing.T) {
	d := New(Config{Environ: func() []string { return []string{"PATH=/usr/bin", "HOME=/Users/probe"} }})
	found := false
	for _, kv := range d.spawnEnv() {
		if strings.HasPrefix(kv, "USER=") && len(kv) > len("USER=") {
			found = true
		}
	}
	if !found {
		t.Fatal("spawn env has no USER although the uid names an account")
	}
	if v := d.secretsVerdict(); !v.Verified {
		t.Fatalf("derived USER broke the allowlist rehearsal: %s", v.Reason)
	}
}

func TestSpawnAndJudgeEnvScrubWSLInteropAtTheDriverBoundary(t *testing.T) {
	previousInfo, previousSpawn, previousJudge := claudeWSLInfo, scrubSpawnWSLInteropEnvFn, scrubJudgeWSLInteropEnvFn
	claudeWSLInfo = func() wsl.Info { return wsl.Info{Detected: true} }
	spawnCalled, judgeCalled := false, false
	scrubSpawnWSLInteropEnvFn = func(env []string) []string {
		spawnCalled = true
		return scrubSpawnWSLInteropEnv(env)
	}
	scrubJudgeWSLInteropEnvFn = func(env []string) []string {
		judgeCalled = true
		return scrubJudgeWSLInteropEnv(env)
	}
	t.Cleanup(func() {
		claudeWSLInfo, scrubSpawnWSLInteropEnvFn, scrubJudgeWSLInteropEnvFn = previousInfo, previousSpawn, previousJudge
	})
	base := []string{"PATH=/usr/bin", "WSL_INTEROP=/run/WSL/socket", "WSL_DISTRO_NAME=Ubuntu", "WSLENV=FOO/u"}
	for name, scrub := range map[string]func([]string) []string{"spawn": scrubSpawnWSLInteropEnv, "judge": scrubJudgeWSLInteropEnv} {
		if got := scrub(base); len(got) != 1 || got[0] != "PATH=/usr/bin" {
			t.Fatalf("Claude %s WSL scrub helper = %q, want only PATH", name, got)
		}
	}
	d := New(Config{Environ: func() []string { return base }})
	spawn := d.spawnEnv()
	judge, err := JudgeEnv(base)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][]string{"spawn": spawn, "judge": judge} {
		if !strings.Contains(strings.Join(got, "\n"), "PATH=/usr/bin") || strings.Contains(strings.Join(got, "\n"), "WSL_") {
			t.Fatalf("Claude %s WSL env scrub = %q", name, got)
		}
	}
	if !spawnCalled || !judgeCalled {
		t.Fatalf("Claude final env boundaries missed WSL scrub: spawn=%t judge=%t", spawnCalled, judgeCalled)
	}
}
