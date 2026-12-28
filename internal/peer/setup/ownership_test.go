package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

func writeMine(t *testing.T, dir string) string {
	t.Helper()
	mine := filepath.Join(dir, "mine.txt")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("the user's own work"), 0o600); err != nil {
		t.Fatal(err)
	}
	return mine
}

func markAsBridge(t *testing.T, dir string) {
	t.Helper()
	doc := filepath.Join(dir, filepath.FromSlash(bridge.CapabilityDocumentPath))
	if err := os.MkdirAll(filepath.Dir(doc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertKept(t *testing.T, path string) {
	t.Helper()
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "the user's own work" {
		t.Fatalf("the user's file was lost: %q, %v", raw, err)
	}
}

func assertRefused(t *testing.T, env Env, r Receipt, force bool) {
	t.Helper()
	if _, err := Uninstall(env, r, UninstallOptions{Apply: true, Force: force}); !errors.Is(err, ErrUninstallRefused) {
		t.Fatalf("Uninstall(force=%v) err = %v, want ErrUninstallRefused", force, err)
	}
}

func TestUninstallKeepsAFolderTheReceiptDoesNotList(t *testing.T) {
	for host, configVar := range map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME"} {
		t.Run(host, func(t *testing.T) {
			home, moved := t.TempDir(), t.TempDir()
			_, prior := installedBridge(t, testEnv(t, home, nil, nil), host, map[string]string{"plugin.json": "{}"})

			sim := registeredClaudeSim()
			if host == "codex" {
				sim = registeredCodexSim()
			}
			elsewhere := testEnvSim(t, home, map[string]*hostSim{host: sim})
			elsewhere.Getenv = func(k string) string {
				if k == configVar {
					return moved
				}
				return ""
			}
			dir, err := bridgeInstallDir(elsewhere, host)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(dir, moved) {
				t.Fatalf("%s did not move the plugin folder: %s", configVar, dir)
			}
			mine := writeMine(t, dir)

			for _, force := range []bool{false, true} {
				assertRefused(t, elsewhere, prior, force)
				assertKept(t, mine)
			}
			if len(sim.calls) != 0 {
				t.Errorf("uninstall changed a host this receipt does not describe: %v", sim.calls)
			}
		})
	}
}

func TestUninstallKeepsAnotherFolderWithTheSameRelativeName(t *testing.T) {
	for host, configVar := range map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME"} {
		t.Run(host, func(t *testing.T) {
			env := testEnv(t, t.TempDir(), nil, nil)
			env.Getenv = func(k string) string {
				if k == configVar {
					return "conf"
				}
				return ""
			}
			t.Chdir(t.TempDir())
			_, prior := installedBridge(t, env, host, map[string]string{"plugin.json": "{}"})

			elsewhere := t.TempDir()
			t.Chdir(elsewhere)
			mine := writeMine(t, filepath.Join(elsewhere, "conf", pluginsSubdir, BridgePluginName))
			for _, force := range []bool{false, true} {
				assertRefused(t, env, prior, force)
				assertKept(t, mine)
			}
		})
	}
}

func TestUninstallKeepsAFolderMadeAfterRemoval(t *testing.T) {
	env := testEnv(t, t.TempDir(), nil, nil)
	dir, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})
	removed, err := Uninstall(env, prior, UninstallOptions{Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	mine := writeMine(t, dir)
	for _, force := range []bool{false, true} {
		assertRefused(t, env, removed, force)
		assertKept(t, mine)
	}
}

func TestUninstallTrustsOnlyAChecksumApplyRecorded(t *testing.T) {
	for _, host := range []string{"claude", "codex"} {
		t.Run(host, func(t *testing.T) {
			env := testEnv(t, t.TempDir(), nil, nil)
			dir, prior := installedBridge(t, env, host, map[string]string{"plugin.json": "{}"})
			mine := writeMine(t, dir)

			refused, err := Uninstall(env, prior, UninstallOptions{Apply: true})
			if !errors.Is(err, ErrUninstallRefused) {
				t.Fatalf("err = %v, want ErrUninstallRefused", err)
			}
			assertRefused(t, env, refused, false)
			assertKept(t, mine)
		})
	}
}

func TestUninstallLeavesAHostSetupSkipped(t *testing.T) {
	env := testEnv(t, t.TempDir(), nil, nil)
	r := newReceipt(env, "apply", nil)
	r.Entries = []Entry{{Capability: CapBridgeAgy, Host: "agy", State: StateUnknown, Outcome: OutcomeSkippedManual}}
	dir, err := bridgeInstallDir(env, "agy")
	if err != nil {
		t.Fatal(err)
	}
	mine := writeMine(t, dir)
	if _, err := Uninstall(env, r, UninstallOptions{Apply: true, Force: true}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	assertKept(t, mine)
}

func bridgeStep(host string, effect Effect) Step {
	if host == "codex" {
		return Step{ID: "bridge.codex", Kind: "plugin_tree_install", Host: host, Capability: CapBridgeCodex, Effect: effect, Reversible: true}
	}
	return Step{ID: "bridge.claude", Kind: "plugin_install", Host: host, Capability: CapBridgeClaude, Effect: effect, Reversible: true}
}

func applySteps(t *testing.T, env Env, prior *Receipt, steps ...Step) (Receipt, error) {
	t.Helper()
	return Apply(env, planWith(t, env, steps...), ApplyOptions{Prior: prior})
}

func savedCopies(t *testing.T, home string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(home, ReplacedRelPath, "*", BridgePluginName, "mine.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestApplyRefusesAFolderThatIsNotABridge(t *testing.T) {
	for _, host := range []string{"claude", "codex"} {
		t.Run(host, func(t *testing.T) {
			env := testEnv(t, t.TempDir(), nil, nil)
			dir, err := bridgeInstallDir(env, host)
			if err != nil {
				t.Fatal(err)
			}
			mine := writeMine(t, dir)
			for range 2 {
				r, err := applySteps(t, env, nil, bridgeStep(host, EffectCreate))
				if !errors.Is(err, ErrApplyFailed) || !strings.Contains(r.Entries[0].Message, dir) {
					t.Fatalf("Apply = %v, %q; want a refusal naming %s", err, r.Entries[0].Message, dir)
				}
				assertKept(t, mine)
				if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
					t.Fatalf("a refused setup left files in the user's folder: %v, %v", files, err)
				}
			}
		})
	}
}

func TestApplySavesChangesMadeInsideABridge(t *testing.T) {
	for _, host := range []string{"claude", "codex"} {
		t.Run(host, func(t *testing.T) {
			home := t.TempDir()
			env := testEnv(t, home, nil, nil)
			dir, err := bridgeInstallDir(env, host)
			if err != nil {
				t.Fatal(err)
			}
			for want := 1; want <= 2; want++ {
				mine := writeMine(t, dir)
				markAsBridge(t, dir)
				r, err := applySteps(t, env, nil, bridgeStep(host, EffectModify))
				if err != nil {
					t.Fatalf("Apply: %v", err)
				}
				saved := savedCopies(t, home)
				if len(saved) != want {
					t.Fatalf("saved copies = %v, want %d; an earlier copy was overwritten or none was made", saved, want)
				}
				for _, s := range saved {
					assertKept(t, s)
				}
				if !strings.Contains(r.Entries[0].Message, filepath.Join(home, filepath.FromSlash(ReplacedRelPath))) {
					t.Errorf("the receipt does not say where the copy is: %q", r.Entries[0].Message)
				}
				if _, err := os.Stat(mine); !os.IsNotExist(err) {
					t.Fatalf("the user's file is inside the folder the receipt now calls peer's: %v", err)
				}
			}
		})
	}
}

func TestApplySavesNothingWhenTheBridgeIsPeers(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	dir, older := installedBridge(t, env, "claude", map[string]string{"plugin.json": "an older release"})
	if _, err := applySteps(t, env, &older, bridgeStep("claude", EffectModify)); err != nil {
		t.Fatal(err)
	}
	if _, err := applySteps(t, env, nil, bridgeStep("claude", EffectModify)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ReplacedRelPath)); !os.IsNotExist(err) {
		t.Fatalf("setup saved a copy of its own files from %s: %v", dir, err)
	}
}

func TestApplyDoesNotAdoptFilesAddedToAnInstalledBridge(t *testing.T) {
	for _, host := range []string{"claude", "codex"} {
		t.Run(host, func(t *testing.T) {
			env := testEnv(t, t.TempDir(), nil, nil)
			first, err := applySteps(t, env, nil, bridgeStep(host, EffectCreate))
			if err != nil {
				t.Fatal(err)
			}
			dir := first.Entries[0].Targets[0].Path

			clean, err := applySteps(t, env, nil, bridgeStep(host, EffectNone))
			if err != nil {
				t.Fatal(err)
			}
			if got := clean.Entries[0].Targets[0]; got != first.Entries[0].Targets[0] {
				t.Fatalf("a repeat setup recorded %+v, want %+v", got, first.Entries[0].Targets[0])
			}

			mine := writeMine(t, dir)
			again, err := applySteps(t, env, &first, bridgeStep(host, EffectNone))
			if err != nil {
				t.Fatal(err)
			}
			assertRefused(t, env, again, false)
			assertKept(t, mine)
		})
	}
}

func TestUninstallKeepsAFolderRollbackPutBack(t *testing.T) {
	env := testEnv(t, t.TempDir(), nil, nil)
	dir, err := bridgeInstallDir(env, "claude")
	if err != nil {
		t.Fatal(err)
	}
	mine := writeMine(t, dir)
	markAsBridge(t, dir)
	r, err := applySteps(t, env, nil, bridgeStep("claude", EffectModify),
		Step{ID: "future.step", Kind: "kind_from_the_future", Capability: CapMCP, Effect: EffectModify})
	if !errors.Is(err, ErrApplyFailed) {
		t.Fatalf("Apply = %v, want ErrApplyFailed", err)
	}
	assertKept(t, mine)
	assertRefused(t, env, r, true)
	assertKept(t, mine)
}
