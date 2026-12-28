package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

func isolate(t *testing.T, platform ...string) string {
	t.Helper()
	home := t.TempDir()
	osName := ""
	if len(platform) != 0 {
		osName = platform[0]
	}
	prev := newEnv
	newEnv = func() setup.Env {
		return setup.Env{
			Getenv: func(k string) string {
				if k == "PEER_MCP_DOTFILES_CONFIG" {
					return filepath.Join(home, "servers.json")
				}
				return ""
			},
			HomeDir:  func() (string, error) { return home, nil },
			LookPath: func(string) (string, error) { return "", os.ErrNotExist },
			Run:      func(string, ...string) ([]byte, error) { return nil, os.ErrNotExist },
			Now:      func() time.Time { return time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC) },
			GoFloor:  setup.GoFloor,
			OS:       osName,
		}
	}
	t.Cleanup(func() { newEnv = prev })
	return home
}

func capture(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	outF, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	errF, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	code = run(args, outF, errF)
	outF.Close()
	errF.Close()
	return code, readFile(t, filepath.Join(dir, "stdout")), readFile(t, filepath.Join(dir, "stderr"))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestNoArgsIsUsageError(t *testing.T) {
	isolate(t)
	code, _, stderr := capture(t)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "usage: peer-setup") {
		t.Errorf("stderr does not carry usage: %s", stderr)
	}
}

func TestApplyRequiresAPlanArtifact(t *testing.T) {
	isolate(t)
	code, _, stderr := capture(t, "apply")
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "--plan") {
		t.Errorf("stderr does not name the required flag: %s", stderr)
	}
	if strings.Contains(stderr, "unknown verb") {
		t.Error("apply reported as unknown; it ships in this build")
	}
}

func TestApplyRefusesPreset(t *testing.T) {
	isolate(t)
	code, _, stderr := capture(t, "apply", "--preset", "standalone", "--plan", "/nonexistent")
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "peer-setup plan") {
		t.Errorf("refusal does not point at the verb that does compute a plan: %s", stderr)
	}
}

func TestAppArmorApplyRefusesUserWritableAgyPath(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "proc/sys/kernel"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "etc/apparmor.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "proc/sys/kernel/apparmor_restrict_unprivileged_userns"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	offender := "/home/u"
	parserCalls := 0
	previous := newAppArmorEnv
	newAppArmorEnv = func() setup.AppArmorEnv {
		return setup.AppArmorEnv{
			GOOS: "linux", Root: root, EUID: 0,
			Getenv: func(string) string { return "" },
			LookPath: func(string) (string, error) {
				return "", os.ErrNotExist
			},
			Lstat: func(path string) (setup.AppArmorPathInfo, error) {
				info := setup.AppArmorPathInfo{UID: 0, Mode: 0o755}
				if path == offender {
					info.UID = 1000
				}
				return info, nil
			},
			Run: func(string, ...string) ([]byte, error) {
				parserCalls++
				return nil, nil
			},
		}
	}
	t.Cleanup(func() { newAppArmorEnv = previous })

	code, stdout, stderr := capture(t, "apparmor", "--apply", "--agy", "/home/u/.local/bin/agy")
	if code == exitOK {
		t.Fatalf("unsafe apply exited zero: stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, offender) {
		t.Fatalf("refusal did not name %s: %s", offender, stderr)
	}
	if strings.Contains(stdout, "applied: profile written and loaded") {
		t.Fatalf("refused apply claimed success: %s", stdout)
	}
	if parserCalls != 0 {
		t.Fatalf("refused apply called apparmor_parser %d time(s)", parserCalls)
	}
	previewCode, previewOut, previewErr := capture(t, "apparmor", "--agy", "/home/u/.local/bin/agy")
	if previewCode != exitOK || previewErr != "" {
		t.Fatalf("unsafe preview stopped working: exit=%d stderr=%q", previewCode, previewErr)
	}
	if !strings.Contains(previewOut, "warning: "+strings.TrimSpace(strings.TrimPrefix(stderr, "peer-setup apparmor:"))) {
		t.Fatalf("preview did not print the apply refusal as a warning:\napply stderr: %s\npreview stdout: %s", stderr, previewOut)
	}
	if strings.Contains(previewOut, "would write and load") {
		t.Fatalf("preview suggested an apply command it would refuse: %s", previewOut)
	}
}

func TestApplyRefusesATamperedArtifact(t *testing.T) {
	home := isolate(t)

	planPath := filepath.Join(home, "plan.json")
	code, _, stderr := capture(t, "plan", "--out", planPath)
	if code != exitOK {
		t.Fatalf("plan: exit = %d: %s", code, stderr)
	}

	raw, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(raw), `"manual": true`, `"manual": false`, 1)
	if edited == string(raw) {
		t.Skip("this machine's plan carries no manual step to flip; nothing to tamper with")
	}
	if err := os.WriteFile(planPath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	code, _, stderr = capture(t, "apply", "--plan", planPath)
	if code != exitTransactionError {
		t.Fatalf("apply on a tampered artifact: exit = %d, want %d", code, exitTransactionError)
	}
	if !strings.Contains(stderr, "digest") {
		t.Errorf("refusal does not mention the digest: %s", stderr)
	}
}

func TestVerifyWritesAReceipt(t *testing.T) {
	home := isolate(t)
	receipt := filepath.Join(home, "receipt.json")

	// Exit code is deliberately not asserted: on a bare temp home most
	// capabilities are legitimately absent, and verify reporting that is
	// correct behavior. What must hold is that it left a readable,
	// digest-valid record either way.
	capture(t, "verify", "--receipt", receipt)

	raw, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatalf("verify wrote no receipt: %v", err)
	}
	var got setup.Receipt
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("receipt is not valid JSON: %v", err)
	}
	if got.Verb != "verify" {
		t.Errorf("receipt verb = %q, want verify", got.Verb)
	}
	if err := got.VerifyDigest(); err != nil {
		t.Errorf("receipt written by verify does not verify: %v", err)
	}
	for _, e := range got.Entries {
		if !e.State.Valid() {
			t.Errorf("entry %s carries undefined state %q", e.Capability, e.State)
		}
		if !e.Outcome.Valid() {
			t.Errorf("entry %s carries undefined outcome %q", e.Capability, e.Outcome)
		}
		if !e.Provenance.Method.Valid() {
			t.Errorf("entry %s carries undefined method %q", e.Capability, e.Provenance.Method)
		}
		if e.State.ProbeOnly() && !e.Provenance.Method.ProvesFunction() {
			t.Errorf("entry %s reports %q via method %q, which could not have observed it",
				e.Capability, e.State, e.Provenance.Method)
		}
	}
}

func TestUnknownVerb(t *testing.T) {
	isolate(t)
	code, _, stderr := capture(t, "frobnicate")
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "unknown verb") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestDetectJSONIsParseable(t *testing.T) {
	isolate(t)
	code, stdout, stderr := capture(t, "detect", "--json")
	if code != exitOK {
		t.Fatalf("exit = %d; stderr: %s", code, stderr)
	}
	var d setup.Detection
	if err := json.Unmarshal([]byte(stdout), &d); err != nil {
		t.Fatalf("detect --json did not emit parseable Detection: %v\n%s", err, stdout)
	}
	if len(d.Hosts) == 0 {
		t.Error("detect --json reported no hosts")
	}
}

func TestDetectReportsClaudeDesktopOnJSONAndHumanSurfaces(t *testing.T) {
	home := isolate(t, "darwin")
	bundle := filepath.Join(home, "Library/Application Support/Claude/Claude Extensions/local.mcpb.peerrobots.peer")
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), []byte(`{"version":"1.2.3"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(home, "Library/Application Support/Claude/Claude Extensions Settings/local.mcpb.peerrobots.peer.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"isEnabled":true,"userConfig":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	code, jsonOut, stderr := capture(t, "detect", "--json")
	if code != exitOK {
		t.Fatalf("detect --json exit = %d; stderr: %s", code, stderr)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jsonOut), &raw); err != nil {
		t.Fatalf("detect --json is not JSON: %v\n%s", err, jsonOut)
	}
	if _, ok := raw["claude_desktop"]; !ok {
		t.Fatalf("detect --json omitted claude_desktop:\n%s", jsonOut)
	}
	var d setup.Detection
	if err := json.Unmarshal([]byte(jsonOut), &d); err != nil {
		t.Fatalf("decode detect --json: %v", err)
	}
	if d.ClaudeDesktop == nil || d.ClaudeDesktop.State != setup.StatePresent || d.ClaudeDesktop.Extension.State != setup.StatePresent || d.ClaudeDesktop.Extension.Version != "1.2.3" || d.ClaudeDesktop.Extension.IsEnabled == nil || !*d.ClaudeDesktop.Extension.IsEnabled {
		t.Fatalf("detect --json Desktop report = %+v, want registered enabled extension", d.ClaudeDesktop)
	}

	code, humanOut, stderr := capture(t, "detect")
	if code != exitOK {
		t.Fatalf("detect exit = %d; stderr: %s", code, stderr)
	}
	for _, want := range []string{
		"claude-desktop present     Claude Desktop",
		"extension present (1.2.3)  enabled true",
	} {
		if !strings.Contains(humanOut, want) {
			t.Errorf("detect output omitted %q:\n%s", want, humanOut)
		}
	}
}

func TestDetectReportsUnknownClaudeDesktopEnablementInHumanOutput(t *testing.T) {
	home := isolate(t, "darwin")
	bundle := filepath.Join(home, "Library/Application Support/Claude/Claude Extensions/local.mcpb.peerrobots.peer")
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), []byte(`{"version":"1.2.3"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(home, "Library/Application Support/Claude/Claude Extensions Settings/local.mcpb.peerrobots.peer.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	code, humanOut, stderr := capture(t, "detect")
	if code != exitOK {
		t.Fatalf("detect exit = %d; stderr: %s", code, stderr)
	}
	if !strings.Contains(humanOut, "extension unknown (1.2.3)  enabled unknown") {
		t.Errorf("detect output did not report unknown enablement:\n%s", humanOut)
	}
}

func TestDetectReportsStaleClaudeDesktopBundleInHumanOutput(t *testing.T) {
	home := isolate(t, "darwin")
	bundle := filepath.Join(home, "Library/Application Support/Claude/Claude Extensions/local.mcpb.peerrobots.peer")
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), []byte(`{"version":"0.9.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	code, humanOut, stderr := capture(t, "detect")
	if code != exitOK {
		t.Fatalf("detect exit = %d; stderr: %s", code, stderr)
	}
	for _, want := range []string{
		"extension absent (0.9.0)",
		"note      peer Desktop extension manifest is present, but Desktop has no matching settings registration",
	} {
		if !strings.Contains(humanOut, want) {
			t.Errorf("detect output omitted %q:\n%s", want, humanOut)
		}
	}
}

func TestPrintReceiptShowsEntryMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "receipt.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	printReceipt(f, setup.Receipt{Entries: []setup.Entry{{
		Capability: "bridge.agy",
		State:      setup.StateUnknown,
		Outcome:    setup.OutcomeSkippedManual,
		Provenance: setup.Provenance{Method: setup.MethodNotVerified},
		Message:    "WARNING: Antigravity CLI (agy) has no configuration-directory override",
	}}}, path)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "WARNING: Antigravity CLI (agy) has no configuration-directory override") {
		t.Errorf("printReceipt omitted entry message:\n%s", raw)
	}
}

func TestPrintPlanShowsWarningWithoutDiscardingNonIsolableHostNotes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	printPlan(f, setup.Plan{
		PeerCommand:       "peer",
		PeerCommandSource: "test",
		Detection: setup.Detection{Hosts: []setup.HostDetection{{
			ID:       "agy",
			Display:  "Antigravity CLI (agy)",
			Isolable: false,
			Notes:    []string{"agy is not on PATH"},
		}}},
	}, "")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"WARNING: Antigravity CLI (agy) has no configuration-directory override",
		"agy is not on PATH",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("printPlan omitted %q:\n%s", want, raw)
		}
	}
}

func TestDetectRejectsPreset(t *testing.T) {
	isolate(t)
	code, _, stderr := capture(t, "detect", "--preset", "fleet")
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "detect: takes no --preset") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPlanRejectsUnknownPreset(t *testing.T) {
	isolate(t)
	code, _, stderr := capture(t, "plan", "--preset", "everything")
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "unknown preset") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPlanJSONRoundTripsThroughLoadPlan(t *testing.T) {
	isolate(t)
	code, stdout, stderr := capture(t, "plan", "--preset", "standalone", "--json")
	if code != exitOK {
		t.Fatalf("exit = %d; stderr: %s", code, stderr)
	}
	pl, err := setup.LoadPlan([]byte(stdout))
	if err != nil {
		t.Fatalf("plan --json output does not load: %v", err)
	}
	if pl.Preset != setup.PresetStandalone {
		t.Errorf("preset = %q", pl.Preset)
	}
}

func TestPlanOutWritesLoadableArtifact(t *testing.T) {
	isolate(t)
	out := filepath.Join(t.TempDir(), "plan.json")
	code, stdout, stderr := capture(t, "plan", "--preset=claude", "--out="+out)
	if code != exitOK {
		t.Fatalf("exit = %d; stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, out) {
		t.Errorf("plan did not report where it wrote the artifact: %s", stdout)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setup.LoadPlan(raw); err != nil {
		t.Fatalf("written plan does not load: %v", err)
	}
}

func TestPlanOutRefusesUnwritableDirectory(t *testing.T) {
	isolate(t)
	out := filepath.Join(t.TempDir(), "no-such-dir", "plan.json")
	code, _, stderr := capture(t, "plan", "--out", out)
	if code != exitTransactionError {
		t.Fatalf("exit = %d, want %d; stderr: %s", code, exitTransactionError, stderr)
	}
	if !strings.Contains(stderr, "cannot stage plan") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPlanFlagRequiresValue(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{{"plan", "--preset"}, {"plan", "--out"}} {
		code, _, stderr := capture(t, args...)
		if code != exitUsage {
			t.Errorf("%v: exit = %d, want %d", args, code, exitUsage)
		}
		if !strings.Contains(stderr, "requires a value") {
			t.Errorf("%v: stderr = %q", args, stderr)
		}
	}
}

func TestPlanHumanOutputNamesTheDigest(t *testing.T) {
	isolate(t)
	code, stdout, stderr := capture(t, "plan")
	if code != exitOK {
		t.Fatalf("exit = %d; stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "digest") {
		t.Errorf("human plan output omits the digest: %s", stdout)
	}
	if !strings.Contains(stdout, "change this machine") {
		t.Errorf("human plan output omits the change summary: %s", stdout)
	}
}

func TestHelpExitsZero(t *testing.T) {
	isolate(t)
	code, stdout, _ := capture(t, "help")
	if code != exitOK {
		t.Fatalf("exit = %d, want %d", code, exitOK)
	}
	if !strings.Contains(stdout, "usage: peer-setup") {
		t.Errorf("stdout = %q", stdout)
	}
}

func TestVersionJSONIsCompactBecauseTheInstallerGrepsIt(t *testing.T) {
	isolate(t)
	code, out, errOut := capture(t, "version", "--json")
	if code != 0 {
		t.Fatalf("version --json exited %d: %s", code, errOut)
	}
	if strings.Contains(out, `": `) {
		t.Errorf("version --json is indented; the Makefile's install self-check greps the compact encoding and will abort the install:\n%s", out)
	}
	if n := strings.Count(strings.TrimSpace(out), "\n"); n != 0 {
		t.Errorf("version --json spans %d extra lines; the self-check matches one string", n+1)
	}
	var probe map[string]any
	if err := json.Unmarshal([]byte(out), &probe); err != nil {
		t.Fatalf("version --json is not valid JSON: %v", err)
	}
	for _, k := range []string{"stamped", "dirty", "version", "commit"} {
		if _, ok := probe[k]; !ok {
			t.Errorf("version --json dropped the %q key the installer and operators both read", k)
		}
	}
}
