package setup

import (
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mcpFixture(t *testing.T, host string) (Env, *hostSim, Plan, ApplyOptions, string) {
	t.Helper()
	home := t.TempDir()
	sim := claudeSim()
	if host == "codex" {
		sim = registeredCodexSim()
		sim.reg = pluginpkg.RegistrationAbsent
		sim.marketplaceAdded = false
	}
	env := testEnvSim(t, home, map[string]*hostSim{host: sim})
	env.Getenv = func(k string) string {
		if k == "PEER_MCP_DOTFILES_CONFIG" {
			return filepath.Join(home, "central.json")
		}
		return ""
	}
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := BuildPlan(env, d, Preset(host))
	if err != nil {
		t.Fatal(err)
	}
	if err := pl.VerifyDigest(); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	var source TreeSource
	var opts ApplyOptions
	file := "mcp-servers.json"
	if host == "claude" {
		source, err = ResolvePayloadSource(env, "")
		opts.PayloadDir = src
	} else {
		source, err = ResolveCodexTreeSource(env, "")
		opts.CodexTreeDir = src
		file = "marketplace/peer/.mcp.json"
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := copyTreeFrom(source.FS, src); err != nil {
		t.Fatal(err)
	}
	return env, sim, pl, opts, filepath.Join(src, filepath.FromSlash(file))
}
func mcpEntry(t *testing.T, r Receipt) Entry {
	t.Helper()
	var entries []Entry
	for _, e := range r.Entries {
		if e.Capability == CapMCP {
			entries = append(entries, e)
		}
	}
	if len(entries) != 1 {
		t.Fatalf("MCP entries=%+v", entries)
	}
	return entries[0]
}
func TestBridgeMCPPlanApplyVerify(t *testing.T) {
	for _, host := range []string{"claude", "codex"} {
		t.Run(host, func(t *testing.T) {
			env, sim, pl, opts, _ := mcpFixture(t, host)
			for _, s := range pl.Steps {
				if s.ID == "mcp.register" {
					t.Fatal("redundant central registration")
				}
			}
			confirm := stepByID(t, pl, "mcp.bridge."+host)
			if confirm.Manual || confirm.Effect != EffectNone || confirm.Kind != "mcp_bridge_confirm" {
				t.Fatalf("confirmation=%+v", confirm)
			}
			r, err := Apply(env, pl, opts)
			if err != nil {
				t.Fatalf("apply: %v receipt=%+v", err, r.Entries)
			}
			e := mcpEntry(t, r)
			if e.State != StatePresent || e.Host != host || e.Provenance.Method != MethodChecksum || e.Outcome != OutcomeUnchanged || len(e.Targets) != 1 || e.Targets[0].SHA256 == "" || !strings.Contains(e.Message, "not exercised") {
				t.Fatalf("receipt=%+v", e)
			}
			if err := r.VerifyDigest(); err != nil {
				t.Fatal(err)
			}
			installed := e.Targets[0].Path
			d, err := Detect(env)
			if err != nil {
				t.Fatal(err)
			}
			repeatPlan, err := BuildPlan(env, d, Preset(host))
			if err != nil {
				t.Fatal(err)
			}
			before := hashTarget(installed)
			startCalls := len(sim.calls)
			repeated, err := Apply(env, repeatPlan, opts)
			if err != nil {
				t.Fatal(err)
			}
			if after := hashTarget(installed); after != before {
				t.Fatalf("repeat changed installed bytes: %+v / %+v", before, after)
			}
			for _, args := range sim.calls[startCalls:] {
				if len(args) > 1 && args[0] == "plugin" && args[1] != "list" {
					t.Fatalf("repeat host mutation: %v", args)
				}
			}
			if mcpEntry(t, repeated).State != StatePresent {
				t.Fatal("repeat lost MCP confirmation")
			}
			for _, e := range repeated.Entries {
				if e.Outcome == OutcomeApplied {
					t.Fatalf("repeat changed %+v", e)
				}
			}
			for _, damage := range []string{"matching", "wrong", "missing", "disabled"} {
				t.Run(damage, func(t *testing.T) {
					original, err := os.ReadFile(installed)
					if err != nil {
						t.Fatal(err)
					}
					defer os.WriteFile(installed, original, 0644)
					oldReg := sim.reg
					defer func() { sim.reg = oldReg }()
					switch damage {
					case "wrong":
						os.WriteFile(installed, []byte(`{"mcpServers":{"peer":{"command":"wrong","args":["mcp-serve"]}}}`), 0644)
					case "missing":
						os.Remove(installed)
					case "disabled":
						sim.reg = pluginpkg.RegistrationDisabled
					}
					vr, err := Verify(env, VerifyOptions{Preset: Preset(host)})
					if err != nil {
						t.Fatal(err)
					}
					ve := mcpEntry(t, vr)
					if (ve.State == StatePresent) != (damage == "matching") {
						t.Fatalf("verify=%+v", ve)
					}
				})
			}
		})
	}
}
func TestBridgeMCPPreflightRefusesBeforeMutation(t *testing.T) {
	for _, host := range []string{"claude", "codex"} {
		for _, kind := range []string{"missing", "wrong", "malformed"} {
			t.Run(host+"/"+kind, func(t *testing.T) {
				env, sim, pl, opts, file := mcpFixture(t, host)
				switch kind {
				case "missing":
					os.Remove(file)
				case "wrong":
					os.WriteFile(file, []byte(`{"mcpServers":{"peer":{"command":"wrong","args":["mcp-serve"]}}}`), 0644)
				case "malformed":
					os.WriteFile(file, []byte("{"), 0644)
				}
				calls := len(sim.calls)
				r, err := Apply(env, pl, opts)
				if !errors.Is(err, ErrApplyFailed) {
					t.Fatalf("err=%v", err)
				}
				if e := mcpEntry(t, r); e.Outcome != OutcomeFailed || e.State == StatePresent {
					t.Fatalf("preflight receipt=%+v", e)
				}
				for _, args := range sim.calls[calls:] {
					if len(args) > 1 && args[0] == "plugin" && args[1] != "list" {
						t.Fatalf("host mutated: %v", args)
					}
				}
				dir, _ := bridgeInstallDir(env, host)
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatalf("tree written: %v", err)
				}
			})
		}
	}
}
func TestBridgeMCPConfirmationChecksAfterInstall(t *testing.T) {
	env, sim, pl, opts, _ := mcpFixture(t, "claude")
	dir, _ := bridgeInstallDir(env, "claude")
	sim.onCall = func(args []string) {
		if len(args) > 1 && args[0] == "plugin" && args[1] == "install" {
			os.Remove(filepath.Join(dir, "plugins/peer/.mcp.json"))
		}
	}
	r, err := Apply(env, pl, opts)
	if !errors.Is(err, ErrApplyFailed) {
		t.Fatalf("err=%v", err)
	}
	e := mcpEntry(t, r)
	if e.Outcome != OutcomeFailed || !strings.Contains(e.Message, "not journal-reversible") {
		t.Fatalf("confirmation=%+v", e)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("tree not rolled back: %v", err)
	}
}
func TestBridgeMCPPresetCentralAndAbsent(t *testing.T) {
	env, _, _, _, _ := mcpFixture(t, "claude")
	d, _ := Detect(env)
	for _, p := range []Preset{PresetStandalone, PresetAllHosts} {
		pl, err := BuildPlan(env, d, p)
		if err != nil {
			t.Fatal(err)
		}
		if p == PresetAllHosts {
			if stepByID(t, pl, "mcp.bridge.claude").Kind != "mcp_bridge_confirm" {
				t.Fatal("all-hosts lost detected bridge MCP")
			}
		} else if !stepByID(t, pl, "mcp.register").Manual {
			t.Fatal("standalone registration must stay manual")
		}
	}
	absent := testEnvSim(t, t.TempDir(), nil)
	ad, _ := Detect(absent)
	pl, err := BuildPlan(absent, ad, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	if !stepByID(t, pl, "mcp.register").Manual {
		t.Fatal("absent host claimed MCP")
	}
}
func TestBridgeMCPSourceResolvedOnce(t *testing.T) {
	env, _, pl, opts, file := mcpFixture(t, "claude")
	first := filepath.Dir(file)
	second := t.TempDir()
	calls := 0
	opts.PayloadDir = ""
	original := env.Getenv
	env.Getenv = func(k string) string {
		if k == PayloadEnvVar {
			calls++
			if calls == 1 {
				return first
			}
			return second
		}
		return original(k)
	}
	r, err := Apply(env, pl, opts)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || mcpEntry(t, r).State != StatePresent {
		t.Fatalf("source re-resolved: calls=%d", calls)
	}
}

func TestBridgeMCPVerifySelectionAndCentral(t *testing.T) {
	home := t.TempDir()
	claude, codex := claudeSim(), registeredCodexSim()
	codex.reg = pluginpkg.RegistrationAbsent
	codex.marketplaceAdded = false
	env := testEnvSim(t, home, map[string]*hostSim{"claude": claude, "codex": codex})
	env.Getenv = func(k string) string {
		if k == "PEER_MCP_DOTFILES_CONFIG" {
			return filepath.Join(home, "central.json")
		}
		return ""
	}
	for _, host := range []string{"claude", "codex"} {
		d, _ := Detect(env)
		pl, err := BuildPlan(env, d, Preset(host))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Apply(env, pl, ApplyOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	caps := []Capability{CapMCP, CapBridgeCodex, CapBridgeClaude}
	r, err := Verify(env, VerifyOptions{Capabilities: caps})
	if err != nil {
		t.Fatal(err)
	}
	if e := mcpEntry(t, r); e.Host != "claude" || e.State != StatePresent {
		t.Fatalf("lexical winner=%+v", e)
	}
	claude.reg = pluginpkg.RegistrationDisabled
	r, err = Verify(env, VerifyOptions{Capabilities: caps})
	if err != nil {
		t.Fatal(err)
	}
	if e := mcpEntry(t, r); e.Host != "codex" || e.State != StatePresent {
		t.Fatalf("fallback=%+v", e)
	}
	codex.reg = pluginpkg.RegistrationDisabled
	r, err = Verify(env, VerifyOptions{Capabilities: caps})
	if err != nil {
		t.Fatal(err)
	}
	if e := mcpEntry(t, r); e.State == StatePresent || !strings.Contains(e.Message, "claude:") || !strings.Contains(e.Message, "codex:") {
		t.Fatalf("missing failure reasons=%+v", e)
	}
	claude.reg = pluginpkg.RegistrationEnabled
	codex.reg = pluginpkg.RegistrationEnabled
	for _, p := range []Preset{PresetStandalone, PresetAllHosts} {
		r, err = Verify(env, VerifyOptions{Preset: p})
		if err != nil {
			t.Fatal(err)
		}
		e := mcpEntry(t, r)
		if p == PresetAllHosts {
			if e.State != StatePresent || e.Host != "claude" {
				t.Fatalf("all-hosts lost registered bridge: %+v", e)
			}
		} else if e.State == StatePresent || e.Host != "" {
			t.Fatalf("manual standalone claimed readiness: %+v", e)
		}
	}
}

func TestBridgeMCPCodexManifestBinding(t *testing.T) {
	env, _, pl, opts, file := mcpFixture(t, "codex")
	manifest := filepath.Join(filepath.Dir(file), ".codex-plugin/plugin.json")
	original, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	wrong := []byte(`{"mcpServers":"./other.json"}`)
	os.WriteFile(manifest, wrong, 0644)
	if _, err := Apply(env, pl, opts); !errors.Is(err, ErrApplyFailed) {
		t.Fatalf("manifest source accepted: %v", err)
	}
	dir, _ := bridgeInstallDir(env, "codex")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("manifest refusal wrote tree")
	}
	os.WriteFile(manifest, original, 0644)
	r, err := Apply(env, pl, opts)
	if err != nil {
		t.Fatal(err)
	}
	installed := mcpEntry(t, r).Targets[0].Path
	os.WriteFile(filepath.Join(filepath.Dir(installed), ".codex-plugin/plugin.json"), wrong, 0644)
	vr, err := Verify(env, VerifyOptions{Preset: PresetCodex})
	if err != nil {
		t.Fatal(err)
	}
	if mcpEntry(t, vr).State == StatePresent {
		t.Fatal("manifest pointing elsewhere confirmed MCP")
	}
}
