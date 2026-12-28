package gemini

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func stubUserTempDirs(t *testing.T, dirs ...string) {
	t.Helper()
	prev := darwinUserTempDirs
	darwinUserTempDirs = func() []string { return dirs }
	t.Cleanup(func() { darwinUserTempDirs = prev })
}

func stubPlatform(t *testing.T, goos string) {
	t.Helper()
	prev := tmpdirPlatform
	tmpdirPlatform = goos
	t.Cleanup(func() { tmpdirPlatform = prev })
}

func TestShellTempDenyRules_DarwinCoversEveryHostTempDir(t *testing.T) {
	stubUserTempDirs(t, "/var/folders/ab/cd/T/", "/private"+"/var/folders/ab/cd/T")
	got, _ := shellTempDenyRules("darwin", "/Users/someone/work/wt")
	for _, want := range []string{
		"write_file(/private/tmp)",
		"write_file(/tmp)",
		"write_file(/private/var/tmp)",
		"write_file(/var/tmp)",
		"write_file(/var/folders/ab/cd/T)",
		"write_file(/private" + "/var/folders/ab/cd/T)",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("deny rules %v lack %s", got, want)
		}
	}
	for _, r := range got {
		if r == "write_file(/)" || r == "write_file(.)" {
			t.Errorf("deny rules carry a root or relative entry: %v", got)
		}
	}
}

func TestShellTempDenyRules_OffDarwinIsEmpty(t *testing.T) {
	stubUserTempDirs(t, "/var/folders/ab/cd/T")
	for _, goos := range []string{"linux", "windows"} {
		if got, _ := shellTempDenyRules(goos, "/private/tmp/wt"); len(got) != 0 {
			t.Errorf("%s: deny rules = %v, want none (Linux is fenced by bwrap and TMPDIR)", goos, got)
		}
	}
}

func TestWorkspaceSpellings_AbsolutizesRelativeWorkspace(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, spelling := range workspaceSpellings(".") {
		if !filepath.IsAbs(filepath.FromSlash(spelling)) {
			t.Fatalf("workspace spelling %q is relative; a relative workspace would miss every absolute temp deny", spelling)
		}
	}
}

func TestScopedHomeWritesTheTempDenyRules(t *testing.T) {
	stubPlatform(t, "darwin")
	stubUserTempDirs(t, "/var/folders/ab/cd/T")
	for _, mode := range []fenceMode{fenceReadOnly, fenceWorkspaceWrite} {
		sh, err := newScopedHome(mode, t.TempDir(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sh.Close)
		blob, err := os.ReadFile(filepath.Join(sh.Root, settingsRelPath))
		if err != nil {
			t.Fatal(err)
		}
		var got agySettings
		if err := json.Unmarshal(blob, &got); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"write_file(/private/tmp)", "write_file(/var/folders/ab/cd/T)"} {
			if !slices.Contains(got.Permissions.Deny, want) {
				t.Errorf("mode %v: settings.json permissions.deny = %v, lacks %s", mode, got.Permissions.Deny, want)
			}
		}
	}
}

func TestVerifyFence_RefusesDriftedTempDenyRules(t *testing.T) {
	stubPlatform(t, "darwin")
	stubUserTempDirs(t, "/var/folders/ab/cd/T")
	prev := omissionAgentShipped
	omissionAgentShipped = true
	t.Cleanup(func() { omissionAgentShipped = prev })

	ws := t.TempDir()
	sh, err := newScopedHome(fenceReadOnly, t.TempDir(), ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sh.Close)
	args := []string{"-p", "x", "--add-dir", ws, "--agent", sh.AgentID, "--sandbox"}
	if v := verifyFence(args, fenceReadOnly, sh, ws); !v.Verified {
		t.Fatalf("happy path not verified: %s", v.Reason)
	}

	cfg := filepath.Join(sh.Root, settingsRelPath)
	s := settingsFor(fenceReadOnly, ws)
	s.Permissions.Deny = s.Permissions.Deny[1:]
	blob, _ := json.Marshal(s)
	if err := os.WriteFile(cfg, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if v := verifyFence(args, fenceReadOnly, sh, ws); v.Verified || !strings.Contains(v.Reason, "permissions.deny") {
		t.Fatalf("verifyFence accepted a settings file missing a temp deny rule: %+v", v)
	}

	darwinUserTempDirs = func() []string { return nil }
	prevRules := shellTempDenyRulesFn
	shellTempDenyRulesFn = func(string, string) ([]string, []string) { return nil, nil }
	t.Cleanup(func() { shellTempDenyRulesFn = prevRules })
	s.Permissions.Deny = nil
	blob, _ = json.Marshal(s)
	if err := os.WriteFile(cfg, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if v := verifyFence(args, fenceReadOnly, sh, ws); v.Verified {
		t.Fatal("verifyFence accepted a darwin engagement with no temp deny rules at all")
	}
}

func useRealTempDenyRules(t *testing.T) {
	t.Helper()
	prev := shellTempDenyRulesFn
	shellTempDenyRulesFn = shellTempDenyRules
	t.Cleanup(func() { shellTempDenyRulesFn = prev })
}

func TestShellTempDenyRules_OmitsTheDirHoldingTheWorkspace(t *testing.T) {
	stubUserTempDirs(t, "/var/folders/ab/cd/T", "/private"+"/var/folders/ab/cd/T")
	for _, ws := range []string{"/var/folders/ab/cd/T/peer-wt", "/private" + "/var/folders/ab/cd/T/peer-wt"} {
		rules, omitted := shellTempDenyRules("darwin", ws)
		if len(omitted) == 0 {
			t.Fatalf("%s: nothing omitted; the parent deny would block the worktree's own tool writes", ws)
		}
		for _, r := range rules {
			if dir := strings.TrimSuffix(strings.TrimPrefix(r, "write_file("), ")"); strings.HasPrefix(ws, dir+"/") {
				t.Errorf("%s: rule %s still denies the worktree's parent", ws, r)
			}
		}
		if !slices.Contains(rules, "write_file(/private/tmp)") {
			t.Errorf("%s: an unrelated temp dir lost its deny: %v", ws, rules)
		}
	}
	// A sibling that only shares a name prefix is not a parent.
	if _, omitted := shellTempDenyRules("darwin", "/private/tmpfoo/wt"); len(omitted) != 0 {
		t.Errorf("/private/tmpfoo/wt omitted %v; a prefix match is not containment", omitted)
	}
	rules, omitted := shellTempDenyRules("darwin", "/Users/someone/work/wt")
	if len(omitted) != 0 || len(rules) != 6 {
		t.Errorf("workspace outside the temp dirs: rules=%v omitted=%v, want all six denies and none omitted", rules, omitted)
	}
	rules, omitted = shellTempDenyRules("darwin", `\private\tmp\wt`)
	if !slices.Contains(omitted, "/private/tmp") || slices.Contains(rules, "write_file(/private/tmp)") {
		t.Errorf("cross-host darwin rules=%v omitted=%v, want /private/tmp omitted for the workspace", rules, omitted)
	}
}

func TestVerifyFence_WorktreeUnderTempDirIsUnverified(t *testing.T) {
	stubPlatform(t, "darwin")
	useRealTempDenyRules(t)
	prev := omissionAgentShipped
	omissionAgentShipped = true
	t.Cleanup(func() { omissionAgentShipped = prev })
	ws := t.TempDir()
	stubUserTempDirs(t, filepath.Dir(ws))
	sh, err := newScopedHome(fenceReadOnly, t.TempDir(), ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sh.Close)
	args := []string{"-p", "x", "--add-dir", ws, "--agent", sh.AgentID, "--sandbox"}
	v := verifyFence(args, fenceReadOnly, sh, ws)
	if v.Verified || !strings.Contains(v.Reason, "its worktree is under ") {
		t.Fatalf("a worktree under a temp dir read verified: %+v", v)
	}

	otherWS := t.TempDir()
	other, err := newScopedHome(fenceReadOnly, t.TempDir(), otherWS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	otherArgs := []string{"-p", "x", "--add-dir", otherWS, "--agent", other.AgentID, "--sandbox"}
	if got := verifyFence(otherArgs, fenceReadOnly, other, otherWS); got.Reason != v.Reason {
		t.Fatalf("temp-worktree reason contains ephemeral rehearsal state: first=%q second=%q", v.Reason, got.Reason)
	}
}
