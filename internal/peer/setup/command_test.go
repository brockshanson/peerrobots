package setup

import (
	"encoding/json"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func TestResolvePeerCommandSiblingThenPATH(t *testing.T) {
	home := t.TempDir()
	pathPeer := fakecli.Path(filepath.Join(t.TempDir(), "path"), "peer")
	env := testEnv(t, home, map[string]string{"peer": pathPeer}, nil)
	c, why := resolvePeerCommand(env.withDefaults(), Detection{Runtime: Component{Path: pathPeer}})
	if c != peerSiblingPath(home) || !strings.Contains(why, "sibling") {
		t.Fatalf("sibling resolution missing: %q %q", c, why)
	}
	env.Executable = func() (string, error) { return "", errors.New("unavailable") }
	c, why = resolvePeerCommand(env.withDefaults(), Detection{Runtime: Component{Path: pathPeer}})
	if c != pathPeer || !strings.Contains(why, "PATH") {
		t.Fatalf("PATH provenance missing: %q %q", c, why)
	}
}

func TestResolvePeerCommandPrefersHomebrewOptPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew does not run on native Windows")
	}
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kegBin := filepath.Join(prefix, "Cellar", "peer", "1.0.0", "bin")
	if err := os.MkdirAll(kegBin, 0o755); err != nil {
		t.Fatal(err)
	}
	env := testEnv(t, kegBin, nil, nil)
	if err := os.MkdirAll(filepath.Join(prefix, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "Cellar", "peer", "1.0.0"), filepath.Join(prefix, "opt", "peer")); err != nil {
		t.Fatal(err)
	}
	c, why := resolvePeerCommand(env.withDefaults(), Detection{})
	if want := peerSiblingPath(filepath.Join(prefix, "opt", "peer", "bin")); c != want || !strings.Contains(why, "sibling") {
		t.Fatalf("got %q (%s), want %q", c, why, want)
	}
}
func TestResolvePeerCommandPrefersHomebrewOptPathFromDetectedRuntime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew does not run on native Windows")
	}
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kegBin := filepath.Join(prefix, "Cellar", "peer", "1.0.0", "bin")
	if err := os.MkdirAll(kegBin, 0o755); err != nil {
		t.Fatal(err)
	}
	kegPeer := fakecli.Install(t, kegBin, "peer", fakecli.Config{})
	if err := os.MkdirAll(filepath.Join(prefix, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "Cellar", "peer", "1.0.0"), filepath.Join(prefix, "opt", "peer")); err != nil {
		t.Fatal(err)
	}
	env := testEnv(t, t.TempDir(), nil, nil)
	env.Executable = func() (string, error) { return "", errors.New("unavailable") }
	c, why := resolvePeerCommand(env.withDefaults(), Detection{Runtime: Component{Path: kegPeer}})
	if want := peerSiblingPath(filepath.Join(prefix, "opt", "peer", "bin")); c != want || !strings.Contains(why, "PATH") {
		t.Fatalf("got %q (%s), want %q", c, why, want)
	}
}
func TestSetupFreezesAbsoluteMCPAndSeatPaths(t *testing.T) {
	for _, host := range []string{"claude", "codex"} {
		t.Run(host, func(t *testing.T) {
			env, _, pl, opts, _ := mcpFixture(t, host)
			planned := pl.PeerCommand
			env.Executable = func() (string, error) { return "/different/setup", nil }
			r, err := Apply(env, pl, opts)
			if err != nil {
				t.Fatal(err)
			}
			e := mcpEntry(t, r)
			if e.State != StatePresent {
				t.Fatalf("MCP not confirmed: %+v", e)
			}
			raw, err := os.ReadFile(e.Targets[0].Path)
			if err != nil {
				t.Fatal(err)
			}
			var d struct {
				Servers map[string]struct {
					Command string `json:"command"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				t.Fatal(err)
			}
			if !filepath.IsAbs(d.Servers["peer"].Command) || d.Servers["peer"].Command != planned {
				t.Fatalf("emitted MCP ignored frozen absolute path: %s", raw)
			}
			path, err := seatpaths.ConfigPath(env.Getenv, env.HomeDir)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var saved map[string]string
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			for _, h := range pl.Detection.Hosts {
				if h.ID == host && saved[host] != h.CommandPath {
					t.Fatalf("setup lost detected seat executable: %s", data)
				}
			}
		})
	}
}
func TestMCPVerificationAcceptsLegacyAndAbsolute(t *testing.T) {
	absolutePeer := fakecli.Path(filepath.Join(t.TempDir(), "peer", "bin"), "peer")
	for _, command := range []string{"peer", absolutePeer} {
		raw, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"peer": map[string]any{"command": command, "args": []string{"mcp-serve"}}}})
		if err := checkPeerMCP(raw); err != nil {
			t.Fatalf("compatible MCP command refused: %s: %v", command, err)
		}
	}
	if err := checkPeerMCP([]byte(`{"mcpServers":{"peer":{"command":"relative/peer","args":["mcp-serve"]}}}`)); err == nil {
		t.Fatal("relative executable accepted")
	}
}
func TestAgyEmittedMCPUsesAbsoluteCommand(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, map[string]string{"agy": filepath.Join(home, "agy")}, map[string]string{filepath.Join(home, "agy"): "1.3.0"})
	d, _ := Detect(env)
	pl, err := BuildPlan(env, d, PresetStandalone)
	if err != nil {
		t.Fatal(err)
	}
	pl.Steps = []Step{{ID: "bridge.agy", Kind: "plugin_install", Host: "agy", Capability: CapBridgeAgy, Effect: EffectCreate}}
	pl.Freeze()
	_, err = Apply(env, pl, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := bridgeInstallDir(env, "agy")
	data, err := os.ReadFile(filepath.Join(dir, "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Servers map[string]struct {
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Servers["peer"].Command != pl.PeerCommand {
		t.Fatalf("agy MCP lost absolute peer command: %s", data)
	}
}
func TestFleetPresetRemoved(t *testing.T) {
	if _, err := ParsePreset("fleet"); err == nil {
		t.Fatal("private fleet preset still selectable")
	}
}

func TestApplyRefusesSeatExecutableDrift(t *testing.T) {
	env, _, pl, opts, _ := mcpFixture(t, "codex")
	old := env.LookPath
	env.LookPath = func(name string) (string, error) {
		if name == "codex" {
			return "/changed/codex", nil
		}
		return old(name)
	}
	r, err := Apply(env, pl, opts)
	if !errors.Is(err, ErrPlanDrift) {
		t.Fatalf("seat path drift was applied: %v %+v", err, r.Drift)
	}
	found := false
	for _, d := range r.Drift {
		if d.Field == "host.codex.command_path" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing seat executable drift witness: %+v", r.Drift)
	}
}
