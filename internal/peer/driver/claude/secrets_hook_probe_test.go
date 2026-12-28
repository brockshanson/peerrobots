package claude

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

func TestRandomizeNonAllowlisted_ChangesOnlyNonAllowlistedValues(t *testing.T) {
	in := []string{
		"PATH=/usr/bin", "HOME=/Users/probe",
		"CLAUDECODE=1", "COREPACK_ENABLE_AUTO_PIN=0", "CLAUDE_CODE_ENTRYPOINT=cli",
	}
	out, err := randomizeNonAllowlisted(in)
	if err != nil {
		t.Fatalf("randomizeNonAllowlisted: %v", err)
	}
	if len(out) != len(in) {
		t.Fatalf("randomizeNonAllowlisted changed the entry count: got %d, want %d", len(out), len(in))
	}

	outByName := make(map[string]string, len(out))
	for _, kv := range out {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("randomizeNonAllowlisted produced a malformed entry %q", kv)
		}
		outByName[name] = value
	}

	for _, allowlistedName := range []string{"PATH", "HOME"} {
		if outByName[allowlistedName] == "" {
			t.Fatalf("allowlisted name %s missing from output", allowlistedName)
		}
	}
	if outByName["PATH"] != "/usr/bin" {
		t.Fatalf("randomizeNonAllowlisted changed an ALLOWLISTED value: PATH = %q, want unchanged %q", outByName["PATH"], "/usr/bin")
	}
	if outByName["HOME"] != "/Users/probe" {
		t.Fatalf("randomizeNonAllowlisted changed an ALLOWLISTED value: HOME = %q, want unchanged %q", outByName["HOME"], "/Users/probe")
	}

	seen := map[string]bool{}
	for _, nonAllowlistedName := range []string{"CLAUDECODE", "COREPACK_ENABLE_AUTO_PIN", "CLAUDE_CODE_ENTRYPOINT"} {
		v := outByName[nonAllowlistedName]
		if v == "" {
			t.Fatalf("non-allowlisted name %s missing from output", nonAllowlistedName)
		}
		if !strings.HasPrefix(v, "peerprobe-") {
			t.Fatalf("randomizeNonAllowlisted did not tag %s's replacement value with the expected prefix: %q", nonAllowlistedName, v)
		}
		if v == "1" || v == "0" || v == "cli" {
			t.Fatalf("randomizeNonAllowlisted left %s at its ORIGINAL low-entropy value %q — the whole point is to "+
				"replace it", nonAllowlistedName, v)
		}
		if seen[v] {
			t.Fatalf("randomizeNonAllowlisted produced a DUPLICATE token %q across two different names — tokens "+
				"must be unique or a coincidental match could no longer be ruled out", v)
		}
		seen[v] = true
	}
}

func TestRandomizeNonAllowlisted_MalformedEntryErrors(t *testing.T) {
	if _, err := randomizeNonAllowlisted([]string{"no-equals-sign"}); err == nil {
		t.Fatal("randomizeNonAllowlisted accepted a malformed entry with no '=' — it must error, not silently skip")
	}
}

func TestHookDumpSettingsJSON_Shape(t *testing.T) {
	dumpFile := "/tmp/does-not-need-to-exist-for-this-test/env-hashes.dump"
	raw := hookDumpSettingsJSON(dumpFile)

	var decoded hookSettings
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("hookDumpSettingsJSON produced invalid JSON: %v\nraw=%s", err, raw)
	}

	groups, ok := decoded.Hooks["SessionStart"]
	if !ok {
		t.Fatalf("settings JSON carries no SessionStart key at all: %s", raw)
	}
	if len(groups) != 1 {
		t.Fatalf("want exactly 1 SessionStart matcher group, got %d: %s", len(groups), raw)
	}
	group := groups[0]
	if len(group.Hooks) != 1 {
		t.Fatalf("want exactly 1 hook command in the SessionStart group, got %d: %s", len(group.Hooks), raw)
	}
	cmd := group.Hooks[0]
	if cmd.Type != "command" {
		t.Fatalf("hook type = %q, want %q", cmd.Type, "command")
	}
	if runtime.GOOS == "windows" {
		if strings.Contains(cmd.Command, "powershell.exe") || strings.Contains(cmd.Command, "bash -c") {
			t.Fatalf("Windows hook command must invoke the portable helper directly from Claude's Git bash hook shell: %q", cmd.Command)
		}
		if !strings.Contains(cmd.Command, secretsProbeDumpHelperMode) {
			t.Fatalf("Windows hook command does not invoke the portable test-binary helper: %q", cmd.Command)
		}
	} else {
		if !strings.HasPrefix(cmd.Command, "bash -c ") {
			t.Fatalf("hook command does not explicitly invoke bash (needed for `read -d ''` and `< <(...)` process "+
				"substitution — see this file's header): %q", cmd.Command)
		}
		if !strings.Contains(cmd.Command, "shasum -a 256") {
			t.Fatalf("hook command does not hash values via shasum -a 256: %q", cmd.Command)
		}
		if !strings.Contains(cmd.Command, "env -0") {
			t.Fatalf("hook command does not iterate the environment via NUL-delimited env -0 (see file header for why "+
				"xargs -I{} was rejected): %q", cmd.Command)
		}
	}
	if !strings.Contains(cmd.Command, dumpFile) {
		t.Fatalf("hook command does not pass the dump file path it was given: %q (want to contain %q)",
			cmd.Command, dumpFile)
	}
	if cmd.Timeout <= 0 {
		t.Fatalf("hook timeout = %d, want a positive bound so a stuck hook cannot hang the probe forever", cmd.Timeout)
	}
}

func TestHookDumpSettingsJSON_QuotesThePath(t *testing.T) {
	dumpFile := "/tmp/weird's path/env-hashes.dump"
	raw := hookDumpSettingsJSON(dumpFile)

	var decoded hookSettings
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("hookDumpSettingsJSON produced invalid JSON for a path containing a quote: %v\nraw=%s", err, raw)
	}
	cmd := decoded.Hooks["SessionStart"][0].Hooks[0].Command
	if runtime.GOOS == "windows" {
		if !strings.Contains(cmd, `'\''`) {
			t.Fatalf("a path containing a single quote was not shell-escaped: %q", cmd)
		}
		return
	}
	if !strings.Contains(cmd, `'\''`) {
		t.Fatalf("a path containing a single quote was not defensively escaped: %q", cmd)
	}
}

func TestHookDumpCommand_WindowsUsesDirectPortableHelper(t *testing.T) {
	helper := `C:\probe dir\claude.test.exe`
	dumpFile := `C:\probe dir\env'hashes.dump`
	cmd := hookDumpCommand("windows", helper, dumpFile)
	for _, want := range []string{helper, secretsProbeDumpHelperMode, `env'\''hashes.dump`, `"$SHELL"`, `"$BASH"`, `$(cygpath -w /)`} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("Windows hook command = %q, want %q", cmd, want)
		}
	}
	if strings.Contains(cmd, "powershell.exe") || strings.Contains(cmd, "bash -c") || strings.Contains(cmd, "shasum") || strings.Contains(cmd, "env -0") {
		t.Fatalf("Windows hook command adds a process that can rewrite the environment: %q", cmd)
	}
}

func TestWindowsShellProbeFacts_NormalizesGitMSYSPathsWithoutRecordingRawValues(t *testing.T) {
	const gitRoot = `C:\Program Files\Git`
	const shellPath = `C:\Program Files\Git\usr\bin\bash.exe`
	facts := windowsShellProbeFacts(shellPath, `/usr/bin/bash`, gitRoot)
	if !facts.recorded || !facts.shellEqualsHook || !facts.shellUnderGitForWindowsRoot {
		t.Fatalf("Git-bash paths did not normalize to recorded true facts: %+v", facts)
	}

	mismatch := windowsShellProbeFacts(`C:\Program Files\Git\bin\bash.exe`, `/usr/bin/bash`, gitRoot)
	if !mismatch.recorded || mismatch.shellEqualsHook || !mismatch.shellUnderGitForWindowsRoot {
		t.Fatalf("distinct Git-bash paths did not preserve the false equality finding: %+v", mismatch)
	}

	outside := windowsShellProbeFacts(`C:\Windows\System32\cmd.exe`, `/usr/bin/bash`, gitRoot)
	if outside.shellUnderGitForWindowsRoot {
		t.Fatalf("a shell outside Git for Windows was marked under its root: %+v", outside)
	}

	path := filepath.Join(t.TempDir(), "env-hashes.dump")
	if status := writeHookDumpHashes(path, []string{"PATH=/fixture/bin"}, facts); status != 0 {
		t.Fatalf("writeHookDumpHashes returned %d, want 0", status)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read recorded facts: %v", err)
	}
	for _, forbidden := range []string{shellPath, `/usr/bin/bash`, gitRoot} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("hook dump exposed a raw path %q instead of a boolean fact: %q", forbidden, raw)
		}
	}
	dump, ok := readHookDump(path)
	if !ok || dump.shellFacts != facts {
		t.Fatalf("recorded facts = %+v (readable=%t), want %+v", dump.shellFacts, ok, facts)
	}
}

func TestWindowsShellAttributionRequiresRecordedEquality(t *testing.T) {
	for _, tc := range []struct {
		name  string
		facts windowsShellFacts
		want  bool
	}{
		{"recorded equality", windowsShellFacts{recorded: true, shellEqualsHook: true}, true},
		{"missing facts", windowsShellFacts{}, false},
		{"recorded mismatch", windowsShellFacts{recorded: true, shellEqualsHook: false}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateWindowsShellAttribution(tc.facts)
			if (err == nil) != tc.want {
				t.Fatalf("validateWindowsShellAttribution(%+v) error = %v, want success=%t", tc.facts, err, tc.want)
			}
		})
	}
}

func TestWriteHookDumpHashes_HashesEveryValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env-hashes.dump")
	env := []string{"CANARY=not-written-raw", "PATH=/fixture/bin"}
	if status := writeHookDumpHashes(path, env); status != 0 {
		t.Fatalf("writeHookDumpHashes returned %d, want 0", status)
	}
	got, ok := readDumpHashes(path)
	if !ok {
		t.Fatal("writeHookDumpHashes did not create a readable dump")
	}
	want, err := hashEnv(env)
	if err != nil {
		t.Fatalf("hashEnv fixture: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("dump hashes = %v, want %v", got, want)
	}
	for name, wantHash := range want {
		if got[name] != wantHash {
			t.Fatalf("dump hash %s = %q, want %q", name, got[name], wantHash)
		}
	}
}

func TestSecretsProbeDumpHelperSubprocess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env-hashes.dump")
	cmd := exec.Command(os.Args[0], secretsProbeDumpHelperMode, path)
	cmd.Env = []string{"CANARY=not-written-raw", "PATH=/fixture/bin"}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("dump helper failed: %v\noutput=%s", err, output)
	}
	got, ok := readDumpHashes(path)
	if !ok {
		t.Fatal("dump helper did not create a readable dump")
	}
	wantEnv := append([]string(nil), cmd.Env...)
	if runtime.GOOS == "windows" {
		const systemRootName = "SYSTEMROOT"
		systemRoot := os.Getenv(systemRootName)
		if systemRoot == "" {
			t.Fatalf("Windows helper expectation needs %s so the helper can start", systemRootName)
		}
		// os/exec supplies SYSTEMROOT when Cmd.Env omits it; the native helper needs that value to start.
		wantEnv = append(wantEnv, systemRootName+"="+systemRoot)
	}
	want, err := hashEnv(wantEnv)
	if err != nil {
		t.Fatalf("hashEnv fixture: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("helper dump hashes = %v, want %v", got, want)
	}
	for name, wantHash := range want {
		if got[name] != wantHash {
			t.Fatalf("helper dump hash %s = %q, want %q", name, got[name], wantHash)
		}
	}
}

func TestSecretsProbeDumpHelperReportsWriteFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "env-hashes.dump")
	cmd := exec.Command(os.Args[0], secretsProbeDumpHelperMode, path)
	cmd.Env = []string{"PATH=/fixture/bin"}
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("dump helper wrote into a missing directory")
	}
	if !strings.Contains(string(output), "peer secrets probe: write hash dump") {
		t.Fatalf("dump helper error did not reach stderr: %q", output)
	}
}

func TestReadDumpHashes_ParsesLinesAndDropsBlanks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "env-hashes.dump")
	content := "HOME=aaa\nPATH=bbb\n\n  TERM=ccc  \n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	hashes, ok := readDumpHashes(path)
	if !ok {
		t.Fatalf("readDumpHashes reported the fixture file as unreadable")
	}
	want := map[string]string{"HOME": "aaa", "PATH": "bbb", "TERM": "ccc"}
	if len(hashes) != len(want) {
		t.Fatalf("readDumpHashes = %v, want %v", hashes, want)
	}
	for name, hash := range want {
		if hashes[name] != hash {
			t.Fatalf("readDumpHashes[%q] = %q, want %q (full: %v)", name, hashes[name], hash, hashes)
		}
	}
}

func TestReadDumpHashes_MissingFileIsInstrumentFailure(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "never-written.dump")

	hashes, ok := readDumpHashes(missing)
	if ok {
		t.Fatalf("readDumpHashes on a nonexistent file reported ok=true (hashes=%v) — this must read as an "+
			"instrument failure, not a measurement of zero survivors", hashes)
	}
	if hashes != nil {
		t.Fatalf("readDumpHashes on a nonexistent file returned non-nil hashes %v alongside ok=false", hashes)
	}
}

func TestReadDumpHashes_EmptyButPresentFileIsDistinctFromMissing(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "empty-but-present.dump")
	if err := os.WriteFile(present, []byte(""), 0o600); err != nil {
		t.Fatalf("write empty fixture: %v", err)
	}

	hashes, ok := readDumpHashes(present)
	if !ok {
		t.Fatalf("readDumpHashes on an empty-but-PRESENT file reported ok=false — it exists and is readable, so " +
			"this must be distinguishable from a missing file")
	}
	if len(hashes) != 0 {
		t.Fatalf("readDumpHashes on an empty file returned %d entries, want 0: %v", len(hashes), hashes)
	}
}

func TestSecretsProbeRun_HasNameAndDebug(t *testing.T) {
	run := secretsProbeRun{
		name:    "unit-fixture",
		ranHook: true,
		hashes:  map[string]string{"PATH": "aaa", "HOME": "bbb"},
		argv:    []string{"claude", "--print"},
		stderr:  "some stderr output",
	}
	if !run.hasName("PATH") {
		t.Fatal("hasName(\"PATH\") = false, want true")
	}
	if run.hasName("PEER_SECRETS_PROBE_CANARY") {
		t.Fatal("hasName on an absent name = true, want false")
	}
	dbg := run.debug()
	if !strings.Contains(dbg, "claude") || !strings.Contains(dbg, "some stderr output") {
		t.Fatalf("debug() dropped context a failure message needs: %q", dbg)
	}
	if strings.Contains(dbg, "aaa") || strings.Contains(dbg, "bbb") {
		t.Fatalf("debug() leaked hash values into a failure message — it must only ever surface argv/stderr: %q", dbg)
	}
}

func TestHashEnv_SameValueSameHash_DifferentValueDifferentHash(t *testing.T) {
	a, err := hashEnv([]string{"FOO=bar"})
	if err != nil {
		t.Fatalf("hashEnv: %v", err)
	}
	b, err := hashEnv([]string{"FOO=bar"})
	if err != nil {
		t.Fatalf("hashEnv: %v", err)
	}
	if a["FOO"] != b["FOO"] {
		t.Fatalf("hashEnv(%q) is not deterministic: %q != %q", "FOO=bar", a["FOO"], b["FOO"])
	}
	c, err := hashEnv([]string{"FOO=different"})
	if err != nil {
		t.Fatalf("hashEnv: %v", err)
	}
	if a["FOO"] == c["FOO"] {
		t.Fatalf("hashEnv gave the SAME hash for two different values %q and %q", "bar", "different")
	}
	if a["FOO"] == "bar" {
		t.Fatalf("hashEnv returned the raw value instead of a hash — this would defeat the point of the probe")
	}
}

func TestHashEnv_MalformedEntryErrors(t *testing.T) {
	if _, err := hashEnv([]string{"no-equals-sign"}); err == nil {
		t.Fatal("hashEnv accepted a malformed entry with no '=' — it must error, not silently skip")
	}
}

func TestClassifyMeasuredHashes_WindowsFoldsNamesBeforeScoringLeaks(t *testing.T) {
	parent, err := hashEnvForPlatform([]string{
		"PSModulePath=peerprobe-parent", "Shell=peerprobe-shell",
	}, "windows")
	if err != nil {
		t.Fatal(err)
	}
	measured, err := hashEnvForPlatform([]string{
		"PSMODULEPATH=peerprobe-parent", "SHELL=peerprobe-shell",
	}, "windows")
	if err != nil {
		t.Fatal(err)
	}
	class := classifyMeasuredHashesForPlatform(measured, parent, "windows")
	if got, want := strings.Join(class.leaked, ","), "PSMODULEPATH,SHELL"; got != want {
		t.Fatalf("case-folded Windows parent values = %+v, want leaks %q", class, want)
	}
	if len(class.cliSet) != 0 || len(class.unknown) != 0 {
		t.Fatalf("case-folded Windows parent values bypassed leak scoring: %+v", class)
	}
	var shellWhy string
	for _, k := range knownCLISetNamesFor("windows") {
		if k.name == "PSMODULEPATH" {
			t.Fatal("PSMODULEPATH remains attributed without a direct-helper re-measurement")
		}
		if k.name == "SHELL" {
			shellWhy = k.why
		}
	}
	if !strings.Contains(shellWhy, "shell_equals_hook_shell=true") || !strings.Contains(shellWhy, "guard fails false or missing") {
		t.Fatalf("Windows SHELL attribution lacks the measured-fact guard: %q", shellWhy)
	}
}

func TestClassifyMeasuredHashes_PartitionsIntoThreeDisjointBuckets(t *testing.T) {
	parent, err := hashEnv([]string{
		"PATH=/usr/bin", "HOME=/Users/probe", "ANTHROPIC_API_KEY=leak-me-value",
		"CLAUDE_CODE_SESSION_ID=parent-session-id",
	})
	if err != nil {
		t.Fatalf("hashEnv(parent): %v", err)
	}
	measured, err := hashEnv([]string{
		"PATH=/usr/bin",
		"HOME=/Users/probe",
		"ANTHROPIC_API_KEY=leak-me-value",
		"CLAUDE_CODE_SESSION_ID=child-set-its-own-id",
		"CLAUDE_CODE_ENTRYPOINT=cli",
	})
	if err != nil {
		t.Fatalf("hashEnv(measured): %v", err)
	}

	class := classifyMeasuredHashes(measured, parent)

	if len(class.allowlisted) != 2 {
		t.Fatalf("allowlisted = %v, want 2 entries (PATH, HOME)", class.allowlisted)
	}
	if len(class.leaked) != 1 || class.leaked[0] != "ANTHROPIC_API_KEY" {
		t.Fatalf("leaked = %v, want exactly [ANTHROPIC_API_KEY]", class.leaked)
	}
	if len(class.cliSet) != 2 {
		t.Fatalf("cliSet = %v, want exactly 2 entries (CLAUDE_CODE_SESSION_ID re-set, CLAUDE_CODE_ENTRYPOINT new)", class.cliSet)
	}
	for _, want := range []string{"CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_ENTRYPOINT"} {
		found := false
		for _, got := range class.cliSet {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("cliSet = %v, want it to contain %q", class.cliSet, want)
		}
	}
}

func TestClassifyMeasuredHashes_ScoresEachBucket(t *testing.T) {
	parent, err := hashEnv([]string{
		"PATH=/usr/bin",
		"PEER_samp0066_RANDOMIZED=peerprobe-0123456789abcdef0123456789abcdef",
		"GEMINI_API_KEY=peerprobe-fedcba9876543210fedcba9876543210",
		"CLAUDE_CODE_SESSION_ID=peerprobe-00112233445566778899aabbccddeeff",
	})
	if err != nil {
		t.Fatalf("hashEnv(parent): %v", err)
	}
	cases := []struct {
		name, measured, want string
	}{
		{"allowlisted", "PATH=/usr/bin", "allowlisted"},
		{"randomized token match", "PEER_samp0066_RANDOMIZED=peerprobe-0123456789abcdef0123456789abcdef", "leaked"},
		{"known cli-set, absent from parent", "CLAUDE_CODE_ENTRYPOINT=cli", "cliSet"},
		{"known cli-set, re-set over parent", "CLAUDE_CODE_SESSION_ID=child-own-id", "cliSet"},
		{"unknown absent name (bashrc export)", "PODCASTINDEX_API_SECRET=from-bashrc", "unknown"},
		{"unknown name overwritten over parent", "GEMINI_API_KEY=from-bashrc", "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			measured, err := hashEnv([]string{tc.measured})
			if err != nil {
				t.Fatalf("hashEnv(measured): %v", err)
			}
			class := classifyMeasuredHashes(measured, parent)
			buckets := map[string][]string{
				"allowlisted": class.allowlisted, "leaked": class.leaked,
				"cliSet": class.cliSet, "unknown": class.unknown,
			}
			for bucket, got := range buckets {
				wantLen := 0
				if bucket == tc.want {
					wantLen = 1
				}
				if len(got) != wantLen {
					t.Fatalf("%q: bucket %s = %v, want it in %s only (full: %+v)", tc.measured, bucket, got, tc.want, class)
				}
			}
		})
	}
}

func TestKnownCLISetNames_DisjointFromAllowlistAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range knownCLISetNames {
		if seen[k.name] {
			t.Fatalf("knownCLISetNames lists %q twice", k.name)
		}
		seen[k.name] = true
		if strings.TrimSpace(k.why) == "" {
			t.Fatalf("knownCLISetNames entry %q has no reason", k.name)
		}
		if envallow.Has(secretsAllowlistSet, k.name) {
			t.Fatalf("knownCLISetNames entry %q is on the secrets allowlist; it can never be scored cli-set", k.name)
		}
	}
	if len(seen) != len(knownCLISetNameSet) {
		t.Fatalf("knownCLISetNameSet has %d names, knownCLISetNames %d", len(knownCLISetNameSet), len(seen))
	}
}

func TestClassifyMeasuredHashes_CleanShippedConstructionReportsNoLeak(t *testing.T) {
	parentEnv := []string{
		"PATH=/usr/bin", "HOME=/Users/probe", "ANTHROPIC_API_KEY=leak-me",
		"SSH_AUTH_SOCK=/tmp/agent.sock", "CLAUDE_CODE_MESSAGING_TOKEN=deadbeef",
	}
	parentHashes, err := hashEnv(parentEnv)
	if err != nil {
		t.Fatalf("hashEnv(parent): %v", err)
	}
	measuredHashes, err := hashEnv(buildSecretsEnv(parentEnv))
	if err != nil {
		t.Fatalf("hashEnv(measured): %v", err)
	}

	class := classifyMeasuredHashes(measuredHashes, parentHashes)
	if len(class.leaked) != 0 {
		t.Fatalf("buildSecretsEnv's own output, re-checked through classifyMeasuredHashes, reports a leak: %v", class.leaked)
	}
	if len(class.unknown) != 0 {
		t.Fatalf("buildSecretsEnv's own output reports unattributed names: %v", class.unknown)
	}
}

func TestShellQuoteSingle_RoundTripsAPlainPath(t *testing.T) {
	path := "/tmp/abc123/env-hashes.dump"
	got := shellQuoteSingle(path)
	want := "'" + path + "'"
	if got != want {
		t.Fatalf("shellQuoteSingle(%q) = %q, want %q", path, got, want)
	}
}
