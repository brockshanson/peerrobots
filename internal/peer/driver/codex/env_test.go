package codex

import (
	"sort"
	"strings"
	"testing"
)

func TestCodexEnv_DropsUnlistedVariables(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/Users/example",
		"CODEX_HOME=/Users/example/.codex",
		"TMPDIR=/tmp",
		"TMPPREFIX=/tmp/evil",
		"TERM=xterm-256color",
		"LANG=en_US.UTF-8",
		"LC_ALL=en_US.UTF-8",
		"LC_CTYPE=en_US.UTF-8",
		"OPENAI_API_KEY=sk-should-not-survive",
		"ANTHROPIC_API_KEY=sk-ant-should-not-survive",
		"AWS_SECRET_ACCESS_KEY=leak",
		"SSH_AUTH_SOCK=/tmp/ssh-agent.sock",
		"UNRELATED_APP_HANDLE=lane-sample0084",
		"BEADS_DOLT_PORT=3308",
		"GITHUB_TOKEN=ghp_shouldnotsurvive",
	}
	deny := []string{
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "AWS_SECRET_ACCESS_KEY",
		"SSH_AUTH_SOCK", "UNRELATED_APP_HANDLE", "BEADS_DOLT_PORT", "GITHUB_TOKEN", "TMPPREFIX",
	}
	allow := []string{
		"PATH", "HOME", "CODEX_HOME", "TMPDIR", "TERM", "LANG", "LC_ALL", "LC_CTYPE",
	}

	got := Env(base)

	gotNames := make(map[string]string, len(got))
	for _, kv := range got {
		name, val, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("Env produced a malformed entry with no '=': %q", kv)
		}
		gotNames[name] = val
	}

	for _, name := range deny {
		if v, leaked := gotNames[name]; leaked {
			t.Errorf("Env leaked %s=%q; the secrets allowlist should have dropped it", name, v)
		}
	}
	for _, name := range allow {
		if _, present := gotNames[name]; !present {
			t.Errorf("Env dropped %s, which is on the allowlist and should have survived", name)
		}
	}
	if len(gotNames) != len(allow) {
		got := make([]string, 0, len(gotNames))
		for name := range gotNames {
			got = append(got, name)
		}
		sort.Strings(got)
		t.Errorf("Env produced %d variables, want exactly the %d allowlisted names; got %v", len(gotNames), len(allow), got)
	}
}

func TestCodexEnv_DropsParentGoCaches(t *testing.T) {
	got := Env([]string{"GOCACHE=/parent/go-build", "GOTMPDIR=/parent/go-tmp", "PATH=/bin"})
	if len(got) != 1 || got[0] != "PATH=/bin" {
		t.Fatalf("Env inherited a parent Go cache or dropped PATH: got %q, want [PATH=/bin]", got)
	}
}

func TestCodexEnv_DropsInheritedManagedMarkers(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"npm_config_user_agent=bun/9.9.9 npm/?",
		"CODEX_MANAGED_PACKAGE_ROOT=/forged/package-root",
		"CODEX_MANAGED_BY_NPM=forged-npm",
		"CODEX_MANAGED_BY_BUN=forged-bun",
		"CODEX_MANAGED_BY_PNPM=forged-pnpm",
		"CODEX_MANAGED_BY_VITE_PLUS=forged-vite-plus",
	}
	for _, entry := range Env(base) {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("Env produced malformed entry %q", entry)
		}
		if name == "npm_config_user_agent" || strings.HasPrefix(name, "CODEX_MANAGED_") {
			t.Fatalf("Env carried inherited manager input %q into the seat environment", entry)
		}
	}
}

func TestVerifyEnvAllowlist_RejectsAnythingOutsideTheList(t *testing.T) {
	if v := verifyEnvAllowlist([]string{"TMPPREFIX=/driver-owned/zsh"}); !v.OK {
		t.Fatalf("verifyEnvAllowlist rejected the driver-owned TMPPREFIX: %+v", v)
	}

	clean := Env([]string{"PATH=/usr/bin", "OPENAI_API_KEY=leak"})
	if v := verifyEnvAllowlist(clean); !v.OK {
		t.Fatalf("verifyEnvAllowlist rejected a slice Env itself produced: %+v", v)
	}

	dirty := append(append([]string{}, clean...), "OPENAI_API_KEY=leak")
	v := verifyEnvAllowlist(dirty)
	if v.OK {
		t.Fatalf("verifyEnvAllowlist accepted a slice carrying OPENAI_API_KEY, which is not on the allowlist")
	}
	if !strings.Contains(v.Reason, "OPENAI_API_KEY") {
		t.Fatalf("verifyEnvAllowlist's reason should name the offending variable, got %q", v.Reason)
	}

	malformed := []string{"NOEQUALSSIGN"}
	v = verifyEnvAllowlist(malformed)
	if v.OK {
		t.Fatalf("verifyEnvAllowlist accepted a malformed entry with no '='")
	}
}
