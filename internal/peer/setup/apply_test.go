package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func planWith(t *testing.T, env Env, steps ...Step) Plan {
	t.Helper()
	d, err := Detect(env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	pl, err := BuildPlan(env, d, PresetStandalone)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	pl.Steps = steps
	if err := pl.Freeze(); err != nil {
		t.Fatalf("Freeze: %v", err)
	}
	return pl
}

func TestApplyRefusesUnfrozenPlan(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)

	pl := planWith(t, env, Step{
		ID: "mcp.register", Kind: "mcp_register", Capability: CapMCP,
		Effect: EffectModify, Summary: "register", Reversible: true,
	})

	pl.Steps[0].Summary = "register something else entirely"

	if _, err := Apply(env, pl, ApplyOptions{}); !errors.Is(err, ErrPlanTampered) {
		t.Fatalf("Apply on an edited plan = %v, want ErrPlanTampered", err)
	}
}

func TestApplyRefusesDrift(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)

	pl := planWith(t, env, Step{
		ID: "runtime.peer", Kind: "runtime", Capability: CapRuntime,
		Effect: EffectNone, Manual: true, Summary: "install peer",
	})

	peer := fakecli.Install(t, home, "peer", fakecli.Config{})
	moved := testEnv(t, home, map[string]string{"peer": peer}, map[string]string{peer: "peer v9.9.9"})

	r, err := Apply(moved, pl, ApplyOptions{})
	if !errors.Is(err, ErrPlanDrift) {
		t.Fatalf("Apply over a moved machine = %v, want ErrPlanDrift", err)
	}
	if len(r.Drift) == 0 {
		t.Fatal("refusal carried no drift detail; the receipt must say WHAT moved")
	}
	if r.Digest == "" {
		t.Fatal("drift refusal receipt was not frozen")
	}
	if err := r.VerifyDigest(); err != nil {
		t.Fatalf("drift refusal receipt does not verify: %v", err)
	}

	if _, err := Apply(moved, pl, ApplyOptions{AllowDrift: true}); err != nil {
		t.Fatalf("Apply with AllowDrift = %v, want nil", err)
	}
}

func TestApplyIgnoresClaudeDesktopDriftForLegacyPlan(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	env.OS = "darwin"

	pl := planWith(t, env)
	if pl.Detection.ClaudeDesktop == nil || pl.Detection.ClaudeDesktop.State != StateAbsent {
		t.Fatalf("planned Claude Desktop detection = %+v, want absent", pl.Detection.ClaudeDesktop)
	}
	// This is the JSON shape an artifact written before ClaudeDesktop was
	// added carries. Re-load it rather than only changing a Go value: the
	// compatibility promise is about stored plans.
	pl.Detection.ClaudeDesktop = nil
	if err := pl.Freeze(); err != nil {
		t.Fatalf("Freeze legacy plan: %v", err)
	}
	raw, err := json.Marshal(pl)
	if err != nil {
		t.Fatalf("marshal legacy plan: %v", err)
	}
	legacy, err := LoadPlan(raw)
	if err != nil {
		t.Fatalf("LoadPlan legacy plan: %v", err)
	}
	if legacy.Detection.ClaudeDesktop != nil {
		t.Fatalf("loaded legacy plan has ClaudeDesktop = %+v, want nil", legacy.Detection.ClaudeDesktop)
	}

	plantClaudeDesktopExtension(t, home, `{"version":"1.2.3"}`, `{"isEnabled":true}`)
	observed, err := Detect(env)
	if err != nil {
		t.Fatalf("Detect changed Desktop state: %v", err)
	}
	if observed.ClaudeDesktop == nil || observed.ClaudeDesktop.Extension.State != StatePresent {
		t.Fatalf("changed Desktop detection = %+v, want registered extension", observed.ClaudeDesktop)
	}

	r, err := Apply(env, legacy, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply legacy plan after Desktop change = %v, want nil", err)
	}
	if len(r.Drift) != 0 {
		t.Fatalf("Desktop-only change appeared in drift: %+v", r.Drift)
	}
}

func TestApply_NonIsolableHostWarnsInReceiptEvenWithOtherHostsIsolated(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	isolatedCodexHome := filepath.Join(home, "rehearsal-codex")
	env.Getenv = func(k string) string {
		if k == "CODEX_HOME" {
			return isolatedCodexHome
		}
		return ""
	}

	pl := planWith(t, env,
		Step{ID: "bridge.agy", Kind: "plugin_install", Host: "agy", Capability: CapBridgeAgy, Effect: EffectCreate, Manual: true, Summary: "agy requires a manual install"},
		Step{ID: "bridge.codex", Kind: "plugin_tree_install", Host: "codex", Capability: CapBridgeCodex, Effect: EffectCreate, Manual: true, Summary: "codex requires a manual install"},
	)
	if h := hostByID(t, pl.Detection, "agy"); h.Isolable {
		t.Fatalf("agy planned as isolable: %+v", h)
	}
	if h := hostByID(t, pl.Detection, "codex"); !h.Isolable || h.ConfigDir != isolatedCodexHome {
		t.Fatalf("codex was not planned against its isolated config directory: %+v", h)
	}

	r, err := Apply(env, pl, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	agy := entryFor(t, r, "bridge.agy")
	if !strings.Contains(agy.Message, "agy requires a manual install") {
		t.Fatalf("manual-step message was overwritten: %q", agy.Message)
	}
	if !strings.Contains(agy.Message, "WARNING:") || !strings.Contains(agy.Message, "has no configuration-directory override") {
		t.Errorf("non-isolable agy receipt omitted warning: %q", agy.Message)
	}
	codex := entryFor(t, r, "bridge.codex")
	if strings.Contains(codex.Message, "WARNING:") {
		t.Errorf("isolable codex receipt carried a live-home warning: %q", codex.Message)
	}
}

func TestApplyNeverPerformsManualSteps(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)

	pl := planWith(t, env, Step{
		ID: "bridge.claude", Kind: "plugin_install", Host: "claude", Capability: CapBridgeClaude,
		Effect: EffectCreate, Manual: true, Summary: "claude is absent; install the host CLI first",
	})

	r, err := Apply(env, pl, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := r.Entries[0].Outcome; got != OutcomeSkippedManual {
		t.Fatalf("manual step outcome = %q, want %q", got, OutcomeSkippedManual)
	}
	if r.Entries[0].Provenance.Method != MethodNotVerified {
		t.Fatalf("a step nobody performed claims method %q; it verified nothing", r.Entries[0].Provenance.Method)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "plugins")); !os.IsNotExist(err) {
		t.Fatal("a manual step created a plugins directory")
	}
}

func TestApplyIdempotent(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	payload := fakePayload(t)

	claudeCmd := writeExecutable(t, home, "claude")
	env = testEnv(t, home,
		map[string]string{"claude": claudeCmd},
		map[string]string{claudeCmd: "2.1.238"})

	pl := planWith(t, env, Step{
		ID: "bridge.claude", Kind: "plugin_install", Host: "claude", Capability: CapBridgeClaude,
		Effect: EffectCreate, Summary: "emit the Claude plugin", Reversible: true,
	})

	first, err := Apply(env, pl, ApplyOptions{PayloadDir: payload, AllowDrift: true})
	if err != nil {
		t.Fatalf("first Apply: %v", err)
	}
	if first.Entries[0].Outcome != OutcomeApplied {
		t.Fatalf("first apply outcome = %q, want applied", first.Entries[0].Outcome)
	}
	firstSum := first.Entries[0].Targets[0].SHA256
	if firstSum == "" {
		t.Fatal("apply recorded no checksum for what it wrote; the receipt is presence-only")
	}

	second, err := Apply(env, pl, ApplyOptions{PayloadDir: payload, AllowDrift: true})
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	if got := second.Entries[0].Targets[0].SHA256; got != firstSum {
		t.Fatalf("re-applying the same plan changed the installed tree:\n first  %s\n second %s", firstSum, got)
	}

	if got := second.Entries[0].Outcome; got != OutcomeUnchanged {
		t.Fatalf("second apply outcome = %q, want %q — the receipt claims a change that did not happen", got, OutcomeUnchanged)
	}
	if second.Entries[0].Outcome.Changed() {
		t.Fatal("Outcome.Changed() is true for a run that changed nothing")
	}
}

func TestApplyRollsBackOnFailure(t *testing.T) {
	home := t.TempDir()
	claudeCmd := writeExecutable(t, home, "claude")
	env := testEnv(t, home,
		map[string]string{"claude": claudeCmd},
		map[string]string{claudeCmd: "2.1.238"})

	prior := filepath.Join(home, ".claude", "plugins", BridgePluginName)
	if err := os.MkdirAll(prior, 0o755); err != nil {
		t.Fatal(err)
	}
	priorFile := filepath.Join(prior, "marker.txt")
	if err := os.WriteFile(priorFile, []byte("PRIOR BRIDGE"), 0o644); err != nil {
		t.Fatal(err)
	}
	markAsBridge(t, prior)

	pl := planWith(t, env,
		Step{
			ID: "bridge.claude", Kind: "plugin_install", Host: "claude", Capability: CapBridgeClaude,
			Effect: EffectModify, Summary: "replace the Claude bridge", Reversible: true,
		},
		Step{
			ID: "future.step", Kind: "kind_from_the_future", Capability: CapMCP,
			Effect: EffectModify, Summary: "something this build has never heard of",
		},
	)

	payload := fakePayload(t)
	r, err := Apply(env, pl, ApplyOptions{PayloadDir: payload, AllowDrift: true})
	if !errors.Is(err, ErrApplyFailed) {
		t.Fatalf("Apply = %v, want ErrApplyFailed", err)
	}

	got, readErr := os.ReadFile(priorFile)
	if readErr != nil {
		t.Fatalf("prior bridge was not restored: %v", readErr)
	}
	if string(got) != "PRIOR BRIDGE" {
		t.Fatalf("prior bridge content = %q, want %q", got, "PRIOR BRIDGE")
	}

	if r.Entries[0].Outcome != OutcomeRolledBack || !r.Entries[0].Reversed {
		t.Fatalf("entry 0 after rollback = outcome %q reversed %v, want rolled-back/true",
			r.Entries[0].Outcome, r.Entries[0].Reversed)
	}
}

func TestApplyRollbackRemovesWhatItCreated(t *testing.T) {
	home := t.TempDir()
	claudeCmd := writeExecutable(t, home, "claude")
	env := testEnv(t, home,
		map[string]string{"claude": claudeCmd},
		map[string]string{claudeCmd: "2.1.238"})

	pl := planWith(t, env,
		Step{
			ID: "bridge.claude", Kind: "plugin_install", Host: "claude", Capability: CapBridgeClaude,
			Effect: EffectCreate, Summary: "emit the Claude plugin", Reversible: true,
		},
		Step{
			ID: "future.step", Kind: "kind_from_the_future", Capability: CapMCP,
			Effect: EffectModify, Summary: "fails",
		},
	)

	if _, err := Apply(env, pl, ApplyOptions{PayloadDir: fakePayload(t), AllowDrift: true}); !errors.Is(err, ErrApplyFailed) {
		t.Fatalf("Apply = %v, want ErrApplyFailed", err)
	}

	installed := filepath.Join(home, ".claude", "plugins", BridgePluginName)
	if _, err := os.Stat(installed); !os.IsNotExist(err) {
		t.Fatalf("rollback left the tree it created at %s; detect would now report a bridge nobody installed", installed)
	}
}

func TestApplyUnresolvablePayloadIsUnavailableNotFailed(t *testing.T) {
	home := t.TempDir()
	claudeCmd := writeExecutable(t, home, "claude")
	env := testEnv(t, home,
		map[string]string{"claude": claudeCmd},
		map[string]string{claudeCmd: "2.1.238"})

	pl := planWith(t, env, Step{
		ID: "bridge.claude", Kind: "plugin_install", Host: "claude", Capability: CapBridgeClaude,
		Effect: EffectCreate, Summary: "emit the Claude plugin", Reversible: true,
	})

	missing := filepath.Join(t.TempDir(), "no-such-payload")
	r, err := Apply(env, pl, ApplyOptions{AllowDrift: true, PayloadDir: missing})
	if err != nil {
		t.Fatalf("Apply = %v; an unresolvable payload must not fail the run", err)
	}
	e := r.Entries[0]
	if e.Outcome != OutcomeUnavailable || e.State != StateUnavailable {
		t.Fatalf("outcome/state = %q/%q, want unavailable/unavailable — an override that names nothing must not quietly install the embedded copy", e.Outcome, e.State)
	}
	for _, want := range []string{"--payload", PayloadEnvVar, missing} {
		if !strings.Contains(e.Message, want) {
			t.Errorf("message does not name %q; it is not actionable:\n%s", want, e.Message)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "plugins", BridgePluginName)); err == nil {
		t.Error("a bridge was installed despite the payload being unresolvable")
	}
}

func TestReceiptDigestSealsEvidence(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	pl := planWith(t, env, Step{
		ID: "runtime.peer", Kind: "runtime", Capability: CapRuntime,
		Effect: EffectNone, Manual: true, Summary: "install peer",
	})
	r, err := Apply(env, pl, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	path := filepath.Join(home, "receipt.json")
	if err := WriteReceipt(path, r); err != nil {
		t.Fatalf("WriteReceipt: %v", err)
	}
	if _, err := ReadReceipt(path); err != nil {
		t.Fatalf("ReadReceipt round trip: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(raw), `"skipped-manual"`, `"applied"`, 1)
	if edited == string(raw) {
		t.Fatal("test did not edit the receipt; fixture drifted")
	}
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReceipt(path); !errors.Is(err, ErrReceiptTampered) {
		t.Fatalf("ReadReceipt on an edited receipt = %v, want ErrReceiptTampered", err)
	}
}

func TestReceiptWrittenModeIsOwnerOnly(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	r := newReceipt(env, "verify", nil)
	if err := r.Freeze(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "sub", "receipt.json")
	if err := WriteReceipt(path, r); err != nil {
		t.Fatalf("WriteReceipt: %v", err)
	}
	assertReceiptOwnerOnly(t, path)
}

func TestWriteReceiptFailsWhenACLSetupFails(t *testing.T) {
	r := newReceipt(testEnv(t, t.TempDir(), nil, nil), "verify", nil)
	if err := r.Freeze(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "receipt.json")
	orig := restrictReceiptACL
	restrictReceiptACL = func(string) error { return errors.New("test ACL refusal") }
	t.Cleanup(func() { restrictReceiptACL = orig })

	err := WriteReceipt(path, r)
	if err == nil || !strings.Contains(err.Error(), "test ACL refusal") {
		t.Fatalf("WriteReceipt ACL failure = %v, want wrapped test ACL refusal", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("receipt appeared despite ACL failure: %v", statErr)
	}
}

func TestWriteReceiptSecuresStagingBeforeBytesAndKeepsReplacement(t *testing.T) {
	r := newReceipt(testEnv(t, t.TempDir(), nil, nil), "verify", nil)
	if err := r.Freeze(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "receipt.json")
	orig := restrictReceiptACL
	calls := 0
	restrictReceiptACL = func(aclPath string) error {
		calls++
		if calls == 1 {
			info, err := os.Stat(aclPath)
			if err != nil {
				return fmt.Errorf("stat staged receipt: %w", err)
			}
			if info.Size() != 0 {
				return fmt.Errorf("staged receipt has %d bytes before its ACL", info.Size())
			}
			return nil
		}
		return fmt.Errorf("unexpected ACL call %d for %s", calls, aclPath)
	}
	t.Cleanup(func() { restrictReceiptACL = orig })
	if err := os.WriteFile(path, []byte("prior receipt\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteReceipt(path, r); err != nil {
		t.Fatalf("WriteReceipt: %v", err)
	}
	if calls != 1 {
		t.Fatalf("ACL calls = %d, want one before receipt bytes arrive", calls)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("receipt disappeared after replacement: %v", statErr)
	}
	got, err := ReadReceipt(path)
	if err != nil {
		t.Fatalf("ReadReceipt replacement: %v", err)
	}
	if got.Digest != r.Digest {
		t.Fatalf("replacement digest = %q, want %q", got.Digest, r.Digest)
	}
}

func withPayloadEnv(env Env, dir string) Env {
	inner := env.Getenv
	env.Getenv = func(k string) string {
		if k == PayloadEnvVar {
			return dir
		}
		if inner == nil {
			return ""
		}
		return inner(k)
	}
	return env
}

func fakePayload(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", `{"name":"peer","version":"0.0.0-test","description":"test payload"}`)
	write("mcp-servers.json", `{"mcpServers":{"peer":{"command":"peer","args":["mcp-serve"]}}}`)
	write("hooks.json", `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"{{PLUGIN_ROOT}}/scripts/session-reconcile.sh","timeout":5}]}]}}`)
	write("commands/ask.md", "# ask\n")
	write("scripts/session-reconcile.sh", "#!/bin/sh\nexit 0\n")
	write("rules/AGENTS.md", "# rules\n")
	return dir
}

func writeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	return fakecli.Install(t, dir, name, fakecli.Config{})
}

func chdir(t *testing.T, dir string) {
	t.Helper()
	prev, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(prev) })
}

func exitErrorFor(t *testing.T, code int) error {
	t.Helper()
	// A real *exec.ExitError from the host shell: sh on unix, cmd on
	// windows, where sh is not on PATH outside Git Bash (the miss surfaced
	// as exec.ErrNotFound and the probe read "unavailable").
	cmd := exec.Command("sh", "-c", "exit "+itoa(code))
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/c", "exit "+itoa(code))
	}
	err := cmd.Run()
	if err == nil {
		t.Fatalf("exit %d returned nil error", code)
	}
	return err
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
