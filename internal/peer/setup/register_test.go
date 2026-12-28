package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

type hostSim struct {
	version            string
	format             string
	reg                pluginpkg.Registration
	registersOnInstall bool
	failVerb           string
	listGarbage        bool

	marketplaceAdded               bool
	unregistersOnRemove            bool
	listFailsWhileMarketplaceAdded bool
	treeGone                       bool

	onCall func(args []string)

	calls [][]string
}

func (h *hostSim) run(args []string) ([]byte, error) {
	h.calls = append(h.calls, append([]string(nil), args...))
	if h.onCall != nil {
		h.onCall(args)
	}
	joined := strings.Join(args, " ")
	if h.failVerb != "" && joined == h.failVerb {
		return []byte("the host refused: " + joined), fmt.Errorf("exit status 1")
	}
	if len(args) == 1 && args[0] == "--version" {
		return []byte(h.version), nil
	}
	switch {
	case len(args) >= 3 && args[0] == "plugin" && args[1] == "marketplace" && args[2] == "add":
		h.marketplaceAdded = true
		return []byte("Successfully added marketplace"), nil
	case len(args) >= 3 && args[0] == "plugin" && args[1] == "marketplace" && args[2] == "remove":
		if !h.marketplaceAdded {
			return []byte("marketplace `peerrobots` is not configured or installed"), fmt.Errorf("exit status 1")
		}
		h.marketplaceAdded = false
		return []byte("Removed marketplace `peerrobots`."), nil
	case len(args) >= 2 && args[0] == "plugin" && args[1] == "list":
		if h.listGarbage {
			return []byte("not json at all"), nil
		}
		if h.listFailsWhileMarketplaceAdded && h.marketplaceAdded && h.treeGone {
			return []byte("Error: failed to load configured marketplace snapshot(s)"), fmt.Errorf("exit status 1")
		}
		return h.listJSON(), nil
	case len(args) >= 2 && args[0] == "plugin" && (args[1] == "install" || args[1] == "add"):
		if h.registersOnInstall {
			h.reg = pluginpkg.RegistrationEnabled
		}
		return []byte("Successfully installed plugin"), nil
	case len(args) >= 2 && args[0] == "plugin" && (args[1] == "uninstall" || args[1] == "remove"):
		if h.reg == pluginpkg.RegistrationAbsent {
			if h.format == pluginpkg.ListFormatCodexObject {
				return []byte("Removed plugin `peer` from marketplace `peerrobots`."), nil
			}
			return []byte(`Failed to uninstall plugin "peer@peerrobots": not found in installed plugins`), fmt.Errorf("exit status 1")
		}
		if h.unregistersOnRemove {
			h.reg = pluginpkg.RegistrationAbsent
		}
		return []byte("Successfully uninstalled plugin: peer"), nil
	}
	return nil, fmt.Errorf("unexpected command: %v", args)
}

func (h *hostSim) listJSON() []byte {
	id := "peer@peerrobots"
	type claudeRow struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	type codexRow struct {
		PluginID  string `json:"pluginId"`
		Installed bool   `json:"installed"`
		Enabled   bool   `json:"enabled"`
	}
	enabled := h.reg == pluginpkg.RegistrationEnabled
	present := h.reg == pluginpkg.RegistrationEnabled || h.reg == pluginpkg.RegistrationDisabled

	if h.format == pluginpkg.ListFormatCodexObject {
		doc := struct {
			Installed []codexRow `json:"installed"`
			Available []codexRow `json:"available"`
		}{Installed: []codexRow{}, Available: []codexRow{}}
		if present {
			doc.Installed = append(doc.Installed, codexRow{PluginID: id, Installed: true, Enabled: enabled})
		}
		out, _ := json.Marshal(doc)
		return out
	}
	rows := []claudeRow{}
	if present {
		rows = append(rows, claudeRow{ID: id, Enabled: enabled})
	}
	out, _ := json.Marshal(rows)
	return out
}

func testEnvSim(t *testing.T, home string, sims map[string]*hostSim) Env {
	t.Helper()
	fakecli.Install(t, home, "peer", fakecli.Config{})
	byPath := map[string]*hostSim{}
	commands := map[string]string{}
	for name, sim := range sims {
		p := writeExecutable(t, home, name)
		commands[name] = p
		byPath[p] = sim
	}
	return Env{
		AgyInspect: func(_ func(string) string, look func(string) (string, error)) (string, string, string) {
			p, err := look("agy")
			if err != nil {
				return "", "", ""
			}
			out, err := byPath[p].run([]string{"--version"})
			if err != nil {
				return "", "", ""
			}
			return p, strings.TrimSpace(string(out)), ""
		},
		Executable: func() (string, error) { return filepath.Join(home, "peer-setup"), nil },
		Getenv:     func(string) string { return "" },
		HomeDir:    func() (string, error) { return home, nil },
		LookPath: func(name string) (string, error) {
			if p, ok := commands[name]; ok {
				return p, nil
			}
			return "", os.ErrNotExist
		},
		Run: func(name string, args ...string) ([]byte, error) {
			sim, ok := byPath[name]
			if !ok {
				return nil, os.ErrNotExist
			}
			return sim.run(args)
		},
		Now:   func() time.Time { return time.Date(2026, 8, 22, 12, 0, 0, 0, time.UTC) },
		Probe: true,
	}
}

func claudeSim() *hostSim {
	return &hostSim{
		version:             "2.1.239",
		format:              pluginpkg.ListFormatClaudeArray,
		reg:                 pluginpkg.RegistrationAbsent,
		registersOnInstall:  true,
		unregistersOnRemove: true,
	}
}

func registeredClaudeSim() *hostSim {
	h := claudeSim()
	h.reg = pluginpkg.RegistrationEnabled
	h.marketplaceAdded = true
	return h
}

func registeredCodexSim() *hostSim {
	return &hostSim{
		version:                        "0.149.0",
		format:                         pluginpkg.ListFormatCodexObject,
		reg:                            pluginpkg.RegistrationEnabled,
		registersOnInstall:             true,
		unregistersOnRemove:            true,
		marketplaceAdded:               true,
		listFailsWhileMarketplaceAdded: true,
	}
}

func registerStep() Step {
	return Step{
		ID: "bridge.claude.register", Kind: "plugin_register", Host: "claude",
		Capability: CapBridgeClaude, Effect: EffectCreate,
		Summary: "register the bridge with Claude Code", Reversible: true,
	}
}

func installStep() Step {
	return Step{
		ID: "bridge.claude", Kind: "plugin_install", Host: "claude",
		Capability: CapBridgeClaude, Effect: EffectCreate,
		Summary: "emit the Claude plugin", Reversible: true,
	}
}

func entryFor(t *testing.T, r Receipt, stepID string) Entry {
	t.Helper()
	for _, e := range r.Entries {
		if e.StepID == stepID {
			return e
		}
	}
	t.Fatalf("receipt has no entry for step %q; entries: %+v", stepID, r.Entries)
	return Entry{}
}

func TestVerifyRefusesToCallAStagedBridgeInstalled(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	sim := claudeSim()
	sim.registersOnInstall = false
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})
	env = withPayloadEnv(env, payload)

	pl := planWith(t, env, installStep())
	if _, err := Apply(env, pl, ApplyOptions{PayloadDir: payload}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	docPath := filepath.Join(home, ".claude", "plugins", BridgePluginName, "plugins", "peer",
		filepath.FromSlash(bridge.CapabilityDocumentPath))
	raw, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("the staged bridge has no capability document, so this test proves nothing: %v", err)
	}
	var doc bridge.CapabilityDoc
	if err := json.Unmarshal(raw, &doc); err != nil || !doc.MeetsFloor() {
		t.Fatalf("the staged capability document must be valid and above the floor for this test to mean anything: %v", err)
	}

	r, err := Verify(env, VerifyOptions{Capabilities: []Capability{CapBridgeClaude}})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	got := r.Entries[0]
	if got.State == StatePresent {
		t.Fatalf("verify reports a bridge Claude Code does not list as %q — apply and verify agree with each other and the host disagrees with both", got.State)
	}
	if got.State != StateAbsent {
		t.Errorf("state = %q, want %q: the host answered and said it does not have it, which is not the same as undetermined", got.State, StateAbsent)
	}
	if got.Provenance.Method != MethodFunctional {
		t.Errorf("provenance method = %q, want %q: the claim came from asking the host, not from reading a file", got.Provenance.Method, MethodFunctional)
	}
	if !strings.Contains(got.Message, "peer-setup apply") {
		t.Errorf("verify names no remedy: %q", got.Message)
	}
}

func TestVerifyReportsPresentOnlyWhenTheHostListsIt(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	sim := claudeSim()
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})
	env = withPayloadEnv(env, payload)

	pl := planWith(t, env, installStep(), registerStep())
	ar, err := Apply(env, pl, ApplyOptions{PayloadDir: payload})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	reg := entryFor(t, ar, "bridge.claude.register")
	if reg.Outcome != OutcomeApplied || reg.State != StatePresent {
		t.Fatalf("register step outcome=%q state=%q: %s", reg.Outcome, reg.State, reg.Message)
	}
	if reg.Provenance.Method != MethodFunctional {
		t.Errorf("register proved itself by %q, want %q", reg.Provenance.Method, MethodFunctional)
	}

	r, err := Verify(env, VerifyOptions{Capabilities: []Capability{CapBridgeClaude}})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	got := r.Entries[0]
	if got.State != StatePresent {
		t.Fatalf("after a real registration verify reports %q: %s", got.State, got.Message)
	}
	if got.Provenance.Method != MethodFunctional {
		t.Errorf("provenance method = %q, want %q", got.Provenance.Method, MethodFunctional)
	}
}

func TestApplyRegisterDrivesTheHostsOwnInstaller(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	sim := claudeSim()
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})

	pl := planWith(t, env, installStep(), registerStep())
	if _, err := Apply(env, pl, ApplyOptions{PayloadDir: payload}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	bridgeDir := filepath.Join(home, ".claude", "plugins", BridgePluginName)
	var sawMarketplaceAdd, sawInstall bool
	for _, c := range sim.calls {
		joined := strings.Join(c, " ")
		if strings.HasPrefix(joined, "plugin marketplace add ") {
			sawMarketplaceAdd = true
			if !strings.Contains(joined, bridgeDir) {
				t.Errorf("marketplace add was pointed at %q, not at the installed bridge root %q", joined, bridgeDir)
			}
		}
		if strings.HasPrefix(joined, "plugin install peer@peerrobots") {
			sawInstall = true
		}
	}
	if !sawMarketplaceAdd {
		t.Errorf("apply never ran `claude plugin marketplace add`; calls: %v", sim.calls)
	}
	if !sawInstall {
		t.Errorf("apply never ran `claude plugin install peer@peerrobots`; calls: %v", sim.calls)
	}

	if _, err := os.Stat(filepath.Join(bridgeDir, ".claude-plugin", "marketplace.json")); err != nil {
		t.Fatalf("apply pointed Claude Code at a directory with no marketplace manifest: %v", err)
	}
}

func TestApplyRegisterRefusesAnInstallerThatChangedNothing(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	sim := claudeSim()
	sim.registersOnInstall = false
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})

	pl := planWith(t, env, installStep(), registerStep())
	ar, err := Apply(env, pl, ApplyOptions{PayloadDir: payload})
	if err == nil {
		_ = err
	}
	reg := entryFor(t, ar, "bridge.claude.register")
	if reg.Outcome != OutcomeFailed {
		t.Fatalf("register outcome = %q after an installer that registered nothing, want %q", reg.Outcome, OutcomeFailed)
	}
	if reg.State != StateAbsent {
		t.Errorf("register state = %q, want %q", reg.State, StateAbsent)
	}
	if !strings.Contains(reg.Message, "still does not list") {
		t.Errorf("the message does not say the host still lacks it: %q", reg.Message)
	}
}

func TestApplyRegisterSurfacesTheHostsOwnComplaint(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	sim := claudeSim()
	sim.failVerb = "plugin install peer@peerrobots --scope user"
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})

	pl := planWith(t, env, installStep(), registerStep())
	ar, _ := Apply(env, pl, ApplyOptions{PayloadDir: payload})
	reg := entryFor(t, ar, "bridge.claude.register")
	if reg.Outcome != OutcomeFailed {
		t.Fatalf("register outcome = %q, want %q", reg.Outcome, OutcomeFailed)
	}
	if !strings.Contains(reg.Message, "the host refused") {
		t.Errorf("the host's own output is missing from the receipt: %q", reg.Message)
	}
}

func TestPlanAlwaysPlansRegistrationForAnInstallableHost(t *testing.T) {
	home := t.TempDir()
	sim := claudeSim()
	sim.reg = pluginpkg.RegistrationEnabled
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})

	d, err := Detect(env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	steps, err := stepsForCapability(env, d, CapBridgeClaude)
	if err != nil {
		t.Fatalf("stepsForCapability: %v", err)
	}
	var reg *Step
	for i := range steps {
		if steps[i].Kind == "plugin_register" {
			reg = &steps[i]
		}
	}
	if reg == nil {
		t.Fatalf("no plugin_register step for an installable host; steps: %+v", steps)
	}
	if reg.Effect != EffectNone {
		t.Errorf("effect = %q for an already-enabled plugin, want %q", reg.Effect, EffectNone)
	}
	if !reg.Reversible {
		t.Error("registration is marked irreversible; claude has a measured Uninstall verb that reverses it")
	}
}

func TestPlanWillNotClaimAnInstallForAHostWithNoMeasuredVerb(t *testing.T) {
	if _, ok := pluginpkg.Installers["agy"]; ok {
		t.Skip("agy has gained a measured install verb; this test's premise is gone and it should be rewritten, not deleted")
	}
	home := t.TempDir()
	env := testEnvSim(t, home, map[string]*hostSim{"agy": {version: "1.1.17"}})

	d, err := Detect(env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	steps, err := stepsForCapability(env, d, CapBridgeAgy)
	if err != nil {
		t.Fatalf("stepsForCapability: %v", err)
	}
	var reg *Step
	for i := range steps {
		if steps[i].Kind == "plugin_register" {
			reg = &steps[i]
		}
	}
	if reg == nil {
		t.Fatalf("no plugin_register step for agy; the capability must stay visible in the plan even when it cannot be performed")
	}
	if !reg.Manual || reg.Effect != EffectNone {
		t.Errorf("agy registration is manual=%v effect=%q, want manual with no effect", reg.Manual, reg.Effect)
	}
	if !strings.Contains(reg.Summary, "written to disk") {
		t.Errorf("the summary does not tell the operator the bridge is only staged: %q", reg.Summary)
	}
}

func TestDetectDistinguishesUnknownFromAbsent(t *testing.T) {
	home := t.TempDir()
	sim := claudeSim()
	sim.listGarbage = true
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})

	d, err := Detect(env)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	for _, h := range d.Hosts {
		if h.ID != "claude" {
			continue
		}
		if h.BridgeRegistration != pluginpkg.RegistrationUnknown {
			t.Errorf("an unparseable plugin list gave registration %q, want %q", h.BridgeRegistration, pluginpkg.RegistrationUnknown)
		}
	}
}
