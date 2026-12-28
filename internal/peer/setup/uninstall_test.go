package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
)

func installedBridge(t *testing.T, env Env, host string, contents map[string]string) (string, Receipt) {
	t.Helper()
	dir, err := bridgeInstallDir(env, host)
	if err != nil {
		t.Fatalf("bridgeInstallDir(%s): %v", host, err)
	}
	for rel, body := range contents {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := newReceipt(env, "apply", nil)
	r.Entries = append(r.Entries, Entry{
		Capability: bridgeCapabilityForHost(host),
		Host:       host,
		State:      StatePresent,
		Outcome:    OutcomeApplied,
		Targets:    []Target{hashTarget(dir)},
		Provenance: Provenance{Method: MethodChecksum},
	})
	if err := r.Freeze(); err != nil {
		t.Fatal(err)
	}
	return dir, r
}

func TestUninstallPreviewChangesNothing(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	dir, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	out, err := Uninstall(env, prior, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if out.Verb != "uninstall-preview" {
		t.Errorf("verb = %q, want uninstall-preview", out.Verb)
	}
	if _, statErr := os.Stat(dir); statErr != nil {
		t.Fatalf("PREVIEW REMOVED THE TREE at %s: %v", dir, statErr)
	}
	e := entryForHost(t, out, "claude")
	if e.Outcome != OutcomeUnchanged {
		t.Errorf("outcome = %q, want %q — a preview changed nothing and must say so", e.Outcome, OutcomeUnchanged)
	}
	if !strings.Contains(e.Provenance.Detail, "PREVIEW") || !strings.Contains(e.Provenance.Detail, dir) {
		t.Errorf("the preview does not name what it would remove: %q", e.Provenance.Detail)
	}
}

func TestUninstallApplyIsIdempotent(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	dir, prior := installedBridge(t, env, "claude", map[string]string{
		"plugin.json":     "{}",
		"commands/ask.md": "# ask\n",
	})

	first, err := Uninstall(env, prior, UninstallOptions{Apply: true})
	if err != nil {
		t.Fatalf("first Uninstall: %v", err)
	}
	if got := entryForHost(t, first, "claude").Outcome; got != OutcomeApplied {
		t.Fatalf("first removal outcome = %q, want %q", got, OutcomeApplied)
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Fatalf("the tree survived a removal that reported applied: %v", statErr)
	}

	second, err := Uninstall(env, prior, UninstallOptions{Apply: true})
	if err != nil {
		t.Fatalf("second Uninstall: %v", err)
	}
	e := entryForHost(t, second, "claude")
	if e.Outcome != OutcomeUnchanged {
		t.Errorf("second removal outcome = %q, want %q — a path that was already gone was not removed by this run",
			e.Outcome, OutcomeUnchanged)
	}
	if e.State != StateAbsent {
		t.Errorf("second removal state = %q, want %q", e.State, StateAbsent)
	}
	if first.Digest == second.Digest {
		t.Error("the two receipts hash identically, so the diff that is supposed to be the evidence is empty")
	}
}

func TestUninstallRefusesADriftedTree(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	dir, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"mine":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := Uninstall(env, prior, UninstallOptions{Apply: true})
	if !errors.Is(err, ErrUninstallRefused) {
		t.Fatalf("Uninstall err = %v, want ErrUninstallRefused", err)
	}
	if _, statErr := os.Stat(dir); statErr != nil {
		t.Fatalf("the drifted tree was removed anyway: %v", statErr)
	}
	e := entryForHost(t, out, "claude")
	if e.Outcome != OutcomeUnavailable {
		t.Errorf("outcome = %q, want %q", e.Outcome, OutcomeUnavailable)
	}
	if e.State != StateStale {
		t.Errorf("state = %q, want %q", e.State, StateStale)
	}
	if !strings.Contains(e.Message, "--force") {
		t.Errorf("the refusal does not name the way past it: %q", e.Message)
	}

	forced, err := Uninstall(env, prior, UninstallOptions{Apply: true, Force: true})
	if err != nil {
		t.Fatalf("forced Uninstall: %v", err)
	}
	if got := entryForHost(t, forced, "claude").Outcome; got != OutcomeApplied {
		t.Errorf("forced outcome = %q, want %q", got, OutcomeApplied)
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Errorf("--force did not remove the tree: %v", statErr)
	}
}

func TestUninstallNeverLeavesTheBridgeDirectory(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	_, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	bystander := filepath.Join(home, "important.txt")
	if err := os.WriteFile(bystander, []byte("not peer's"), 0o644); err != nil {
		t.Fatal(err)
	}
	prior.Entries[0].Targets = []Target{{Path: bystander, SHA256: "deadbeef"}}

	if _, err := Uninstall(env, prior, UninstallOptions{Apply: true, Force: true}); !errors.Is(err, ErrUninstallRefused) {
		t.Fatalf("Uninstall err = %v, want ErrUninstallRefused", err)
	}
	if _, statErr := os.Stat(bystander); statErr != nil {
		t.Fatalf("uninstall removed a path the receipt named but bridgeInstallDir did not: %v", statErr)
	}
}

func TestUninstallNeverTouchesTheRuntime(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	_, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	out, err := Uninstall(env, prior, UninstallOptions{Apply: true, Scope: ScopeAll})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	for _, e := range out.Entries {
		if e.Capability == CapRuntime && e.Outcome.Changed() {
			t.Errorf("the widest scope changed the runtime capability: %+v", e)
		}
	}
}

func TestUninstallMCPIsReportedNotPerformed(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	_, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	out, err := Uninstall(env, prior, UninstallOptions{Scope: ScopeMCP})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	var found bool
	for _, e := range out.Entries {
		if e.Capability != CapMCP {
			continue
		}
		found = true
		if e.Outcome != OutcomeSkippedManual {
			t.Errorf("mcp outcome = %q, want %q", e.Outcome, OutcomeSkippedManual)
		}
		if !strings.Contains(e.Message, "by hand") {
			t.Errorf("the mcp entry does not tell the operator what to do: %q", e.Message)
		}
	}
	if !found {
		t.Error("--reset-scope mcp produced no mcp entry, which reads as 'nothing to do'")
	}

	narrow, err := Uninstall(env, prior, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	for _, e := range narrow.Entries {
		if e.Capability == CapMCP {
			t.Errorf("the bridges scope produced an mcp entry: %+v", e)
		}
	}
}

func TestUninstallWithNothingInstalledSaysSo(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	empty := newReceipt(env, "apply", nil)
	if err := empty.Freeze(); err != nil {
		t.Fatal(err)
	}

	out, err := Uninstall(env, empty, UninstallOptions{Apply: true})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(out.Entries) != 1 {
		t.Fatalf("got %d entries, want exactly one explanatory entry", len(out.Entries))
	}
	if !strings.Contains(out.Entries[0].Message, "nothing to remove") {
		t.Errorf("the empty case does not explain itself: %q", out.Entries[0].Message)
	}
	if !strings.Contains(out.Entries[0].Message, "Remove the peer binary by hand") {
		t.Errorf("the empty case does not say what it will never do: %q", out.Entries[0].Message)
	}
}

func TestParseResetScopeRefusesTheUnknown(t *testing.T) {
	for _, good := range KnownResetScopes() {
		if got, err := ParseResetScope(string(good)); err != nil || got != good {
			t.Errorf("ParseResetScope(%q) = %q, %v", good, got, err)
		}
	}
	// The typo must not fall back to the default. A removal the operator
	// did not ask for is the one failure this verb cannot afford.
	if _, err := ParseResetScope("evertyhing"); err == nil {
		t.Error("an unknown scope was accepted")
	}
}

func entryForHost(t *testing.T, r Receipt, host string) Entry {
	t.Helper()
	for _, e := range r.Entries {
		if e.Host == host {
			return e
		}
	}
	t.Fatalf("no entry for host %q in %+v", host, r.Entries)
	return Entry{}
}

func TestUninstallDrivesTheHostsOwnUnRegistration(t *testing.T) {
	home := t.TempDir()
	sim := registeredClaudeSim()
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})
	dir, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	out, err := Uninstall(env, prior, UninstallOptions{Apply: true})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	e := entryForHost(t, out, "claude")
	if e.Outcome != OutcomeApplied {
		t.Fatalf("outcome = %q, want %q: %s", e.Outcome, OutcomeApplied, e.Message)
	}
	if sim.reg != pluginpkg.RegistrationAbsent {
		t.Errorf("the host still reports the plugin %q after uninstall — this is the bead", sim.reg)
	}
	if sim.marketplaceAdded {
		t.Error("the marketplace is still registered; uninstall reversed the install and not the marketplace add")
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Errorf("the tree survived: %v", statErr)
	}
	if e.Provenance.Method != MethodFunctional {
		t.Errorf("method = %q, want %q — the host answered, and the receipt must say the answer is why",
			e.Provenance.Method, MethodFunctional)
	}
	if e.Message != "" {
		t.Errorf("a clean uninstall left an operator message, so something is still being disclosed: %q", e.Message)
	}
	if strings.Contains(e.Message, "STILL LISTS") {
		t.Error("the retired disclosure survived a change that made it untrue")
	}
}

func TestUninstallUnRegistersBeforeRemovingTheTree(t *testing.T) {
	home := t.TempDir()
	sim := registeredClaudeSim()
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})
	dir, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	var askedAfterTreeWentAway []string
	sim.onCall = func(args []string) {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			askedAfterTreeWentAway = append(askedAfterTreeWentAway, strings.Join(args, " "))
		}
	}
	if _, err := Uninstall(env, prior, UninstallOptions{Apply: true}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(askedAfterTreeWentAway) > 0 {
		t.Errorf("the host was asked %v only AFTER the marketplace root was deleted; codex cannot answer in that state", askedAfterTreeWentAway)
	}
	if len(sim.calls) == 0 {
		t.Fatal("the host was never asked anything at all")
	}
}

func TestUninstallRefusesToRemoveTheTreeWhenTheHostStillListsIt(t *testing.T) {
	home := t.TempDir()
	sim := registeredClaudeSim()
	sim.unregistersOnRemove = false
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})
	dir, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	out, err := Uninstall(env, prior, UninstallOptions{Apply: true})
	if !errors.Is(err, ErrUninstallFailed) {
		t.Fatalf("Uninstall err = %v, want ErrUninstallFailed", err)
	}
	e := entryForHost(t, out, "claude")
	if e.Outcome != OutcomeFailed {
		t.Errorf("outcome = %q, want %q", e.Outcome, OutcomeFailed)
	}
	if _, statErr := os.Stat(dir); statErr != nil {
		t.Fatalf("THE TREE WAS REMOVED while the host still lists the plugin, which is the dangling state itself: %v", statErr)
	}
	if !strings.Contains(e.Message, "its files were kept") {
		t.Errorf("the receipt does not tell the operator the tree was kept, or why: %q", e.Message)
	}
}

func TestUninstallRecoversAHostJammedByItsOwnStaleMarketplace(t *testing.T) {
	home := t.TempDir()
	sim := registeredCodexSim()
	sim.reg = pluginpkg.RegistrationEnabled
	sim.treeGone = true
	env := testEnvSim(t, home, map[string]*hostSim{"codex": sim})
	_, prior := installedBridge(t, env, "codex", map[string]string{"plugin.json": "{}"})
	dir, err := bridgeInstallDir(env, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	out, err := Uninstall(env, prior, UninstallOptions{Apply: true})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	e := entryForHost(t, out, "codex")
	if sim.marketplaceAdded {
		t.Error("the stale marketplace is still configured, so codex still cannot answer plugin list")
	}
	if sim.reg != pluginpkg.RegistrationAbsent {
		t.Errorf("codex still reports the plugin %q", sim.reg)
	}
	if e.Outcome != OutcomeApplied {
		t.Errorf("outcome = %q, want %q: a run that un-registered something changed this machine", e.Outcome, OutcomeApplied)
	}
}

func TestUninstallPreviewNamesTheUnRegistrationItWouldDrive(t *testing.T) {
	home := t.TempDir()
	sim := registeredClaudeSim()
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})
	_, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	out, err := Uninstall(env, prior, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	e := entryForHost(t, out, "claude")
	inst, ok := pluginpkg.Installers["claude"]
	if !ok {
		t.Fatal("claude has no Installers entry; this test's premise is gone")
	}
	for _, want := range []string{
		strings.Join(inst.Args(inst.Uninstall, ""), " "),
		strings.Join(inst.Args(inst.MarketplaceRemove, ""), " "),
	} {
		if !strings.Contains(e.Provenance.Detail, want) {
			t.Errorf("the preview does not name %q that an apply would run: %q", want, e.Provenance.Detail)
		}
	}
	if len(sim.calls) != 0 {
		t.Errorf("A PREVIEW RAN COMMANDS AGAINST THE HOST: %v", sim.calls)
	}
	if sim.reg != pluginpkg.RegistrationEnabled || !sim.marketplaceAdded {
		t.Error("a preview changed the host's registration")
	}
}

func TestUninstallStillDisclosesWhatItCannotAsk(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	_, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})

	out, err := Uninstall(env, prior, UninstallOptions{Apply: true})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	e := entryForHost(t, out, "claude")
	if e.Outcome != OutcomeApplied {
		t.Fatalf("outcome = %q, want %q", e.Outcome, OutcomeApplied)
	}
	if e.Message == "" {
		t.Fatal("the tree was removed and the host could not be asked anything, and the receipt says nothing about it")
	}
	inst, ok := pluginpkg.Installers["claude"]
	if !ok {
		t.Fatal("claude has no Installers entry; this test's premise is gone")
	}
	for _, want := range []string{
		strings.Join(inst.Args(inst.Uninstall, ""), " "),
		strings.Join(inst.List, " "),
	} {
		if !strings.Contains(e.Message, want) {
			t.Errorf("the remedy does not name the host's own command %q: %q", want, e.Message)
		}
	}
	if e.Provenance.Method == MethodFunctional {
		t.Error("method is functional, but no host function was ever reached")
	}
}
