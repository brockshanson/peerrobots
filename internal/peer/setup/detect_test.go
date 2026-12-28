package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func peerSiblingPath(home string) string { return fakecli.Path(home, "peer") }

func testEnv(t *testing.T, home string, commands map[string]string, outputs map[string]string) Env {
	t.Helper()
	fakecli.Install(t, home, "peer", fakecli.Config{})
	return Env{
		AgyInspect: func(_ func(string) string, look func(string) (string, error)) (string, string, string) {
			p, err := look("agy")
			if err != nil {
				return "", "", ""
			}
			return p, strings.TrimSpace(outputs[p]), ""
		},
		Executable: func() (string, error) { return filepath.Join(home, "peer-setup"), nil },
		Getenv: func(k string) string {
			if k == "PATH" {
				return ""
			}
			return ""
		},
		HomeDir: func() (string, error) { return home, nil },
		LookPath: func(name string) (string, error) {
			if p, ok := commands[name]; ok {
				return p, nil
			}
			return "", os.ErrNotExist
		},
		Run: func(name string, args ...string) ([]byte, error) {
			if out, ok := outputs[name]; ok {
				return []byte(out), nil
			}
			return nil, os.ErrNotExist
		},
		Now:   func() time.Time { return time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC) },
		Probe: true,
	}
}

func validDoc(contractVersion string, inlineResult bool) bridge.CapabilityDoc {
	return bridge.CapabilityDoc{
		BridgeCapabilityVersion: "1.0.0",
		BridgeContractVersion:   contractVersion,
		Host:                    bridge.Host{ID: "claude", Version: "2.1.238"},
		Capabilities:            bridge.Capabilities{InlineResult: inlineResult, MCP: true},
		Tools: []bridge.Tool{
			{Name: "peer_ask", Intent: bridge.IntentConsult, Effect: bridge.EffectEngage},
		},
	}
}

func currentDoc(t *testing.T, host string) bridge.CapabilityDoc {
	t.Helper()
	digest, err := expectedPayloadDigest(Env{}, host)
	if err != nil {
		t.Fatalf("expectedPayloadDigest(%s): %v", host, err)
	}
	doc := validDoc(bridge.ContractVersion, true)
	doc.PayloadDigest = digest
	return doc
}

func plantBridge(t *testing.T, home, hostDir string, doc bridge.CapabilityDoc) string {
	t.Helper()
	dir := filepath.Join(home, hostDir, "plugins", "marketplaces", "peerrobots", "plugins", "peer",
		filepath.Dir(filepath.FromSlash(bridge.CapabilityDocumentPath)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filepath.Base(bridge.CapabilityDocumentPath))
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func hostByID(t *testing.T, d Detection, id string) HostDetection {
	t.Helper()
	for _, h := range d.Hosts {
		if h.ID == id {
			return h
		}
	}
	t.Fatalf("detection has no host %q", id)
	return HostDetection{}
}

func TestDetectEmptyMachine(t *testing.T) {
	home := t.TempDir()
	d, err := Detect(testEnv(t, home, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if d.Runtime.State != StateAbsent {
		t.Errorf("runtime state = %q, want absent on a machine with no peer", d.Runtime.State)
	}
	if d.GoToolchain.State != StateAbsent {
		t.Errorf("go toolchain state = %q, want absent", d.GoToolchain.State)
	}
	if len(d.Hosts) == 0 {
		t.Fatal("detection reported no hosts at all; it should report every pluginpkg.Surfaces entry as absent")
	}
	for _, h := range d.Hosts {
		if h.State != StateAbsent {
			t.Errorf("host %s state = %q, want absent", h.ID, h.State)
		}
	}
}

func TestDetectNeverReturnsUnauthorized(t *testing.T) {
	home := t.TempDir()
	plantBridge(t, home, ".claude", validDoc(bridge.ContractVersion, true))
	d, err := Detect(testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude"},
		map[string]string{"/usr/bin/claude": "2.1.238"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range d.Hosts {
		if h.State == StateUnauthorized || h.State == StateUnhealthy {
			t.Errorf("host %s state = %q; detection performs no functional probe and must not claim a probe-only state", h.ID, h.State)
		}
		if h.BridgeState == StateUnauthorized {
			t.Errorf("host %s bridge state = unauthorized; only a functional probe can determine that", h.ID)
		}
	}
}

func TestDetectFindsMatchingBridge(t *testing.T) {
	home := t.TempDir()
	want := plantBridge(t, home, ".claude", currentDoc(t, "claude"))
	d, err := Detect(testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude"},
		map[string]string{"/usr/bin/claude": "2.1.238 (Claude Code)"}))
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.State != StatePresent {
		t.Fatalf("claude state = %q, want present", h.State)
	}
	if h.Version != "2.1.238 (Claude Code)" {
		t.Errorf("claude version = %q", h.Version)
	}
	if h.BridgeState != StatePresent {
		t.Fatalf("bridge state = %q, want present", h.BridgeState)
	}
	if h.Bridge == nil || h.Bridge.CapabilityDocPath != want {
		t.Errorf("capability doc path = %+v, want %s", h.Bridge, want)
	}
	if h.Bridge.Skew != SkewMatched {
		t.Errorf("skew = %q, want matched", h.Bridge.Skew)
	}
	if !h.Bridge.MeetsFloor {
		t.Error("MeetsFloor = false for a document with a consult tool and inline_result")
	}
}

func TestDetectStaleBridge(t *testing.T) {
	home := t.TempDir()
	plantBridge(t, home, ".claude", validDoc("0.9.0", true))
	d, err := Detect(testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude"},
		map[string]string{"/usr/bin/claude": "2.1.238"}))
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.BridgeState != StateStale {
		t.Fatalf("bridge state = %q, want stale", h.BridgeState)
	}
	if h.Bridge.Skew != SkewBridgeOlder {
		t.Errorf("skew = %q, want bridge-older", h.Bridge.Skew)
	}
}

func TestDetectBelowFloorBridgeIsUnhealthy(t *testing.T) {
	home := t.TempDir()
	plantBridge(t, home, ".claude", validDoc(bridge.ContractVersion, false))
	d, err := Detect(testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude"},
		map[string]string{"/usr/bin/claude": "2.1.238"}))
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.BridgeState != StateUnhealthy {
		t.Fatalf("bridge state = %q, want unhealthy for a below-floor document", h.BridgeState)
	}
}

func TestDetectUnparseableBridgeIsUnavailable(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "plugins", "peer",
		filepath.Dir(filepath.FromSlash(bridge.CapabilityDocumentPath)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.Base(bridge.CapabilityDocumentPath)), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := Detect(testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude"},
		map[string]string{"/usr/bin/claude": "2.1.238"}))
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.BridgeState != StateUnavailable {
		t.Fatalf("bridge state = %q, want unavailable for an unparseable document", h.BridgeState)
	}
	if h.Bridge == nil || h.Bridge.CapabilityDocPath == "" {
		t.Error("an unparseable document should still report WHERE it is; that path is the whole fix")
	}
}

func TestDetectAgyPluginRootIsUnknownNotAbsent(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o755); err != nil {
		t.Fatal(err)
	}
	d, err := Detect(testEnv(t, home,
		map[string]string{"agy": "/usr/bin/agy"},
		map[string]string{"/usr/bin/agy": "1.1.15"}))
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "agy")
	if h.BridgeState != StateUnknown {
		t.Fatalf("agy bridge state = %q, want unknown: its plugin root has never been observed on this all-hosts", h.BridgeState)
	}
	if h.Isolable {
		t.Error("agy reported isolable; it has no config-dir override, which is why its rehearsal needs a separate machine")
	}
}

func TestDetectHostConfigDirOverride(t *testing.T) {
	home := t.TempDir()
	alt := t.TempDir()
	env := testEnv(t, home, nil, nil)
	env.Getenv = func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return alt
		}
		return ""
	}
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.ConfigDir != alt {
		t.Fatalf("config dir = %q, want the CLAUDE_CONFIG_DIR override %q", h.ConfigDir, alt)
	}
	found := false
	for _, n := range h.Notes {
		if strings.Contains(n, "CLAUDE_CONFIG_DIR is set") {
			found = true
		}
	}
	if !found {
		t.Errorf("an overridden config dir must be reported as such; notes were %v", h.Notes)
	}
}

func plantClaudeDesktopExtension(t *testing.T, home, manifest, settings string) {
	t.Helper()
	bundle := filepath.Join(home, "Library/Application Support/Claude/Claude Extensions", "local.mcpb.peerrobots.peer")
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if settings == "" {
		return
	}
	settingsPath := filepath.Join(home, "Library/Application Support/Claude/Claude Extensions Settings", "local.mcpb.peerrobots.peer.json")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
}

// desktopTreeSnapshot records the boundary Detect promises not to cross. It
// deliberately includes directories as well as files: a detector that made a
// missing parent directory would otherwise look read-only to a file-only
// comparison.
type desktopTreeSnapshot struct {
	Paths map[string]desktopPathSnapshot
}

type desktopPathSnapshot struct {
	Bytes    int64
	Modified time.Time
}

func snapshotDesktopTree(t *testing.T, home string) desktopTreeSnapshot {
	t.Helper()
	paths := make(map[string]desktopPathSnapshot)
	err := filepath.Walk(home, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		paths[rel] = desktopPathSnapshot{Bytes: info.Size(), Modified: info.ModTime()}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot fixture home: %v", err)
	}
	return desktopTreeSnapshot{Paths: paths}
}

func TestDetectClaudeDesktopExtensionPresentAbsentAndStaleUnmarked(t *testing.T) {
	const extensionID = "local.mcpb.peerrobots.peer"
	for _, tc := range []struct {
		name             string
		setup            func(t *testing.T, home string)
		wantDesktop      State
		wantExtension    State
		wantVersion      string
		wantEnabled      *bool
		wantNoteContains string
		readOnlyBundle   bool
	}{
		{
			name: "registered extension present",
			setup: func(t *testing.T, home string) {
				t.Helper()
				plantClaudeDesktopExtension(t, home, `{"version":"1.2.3"}`, `{"isEnabled":true,"userConfig":{}}`)
			},
			wantDesktop:   StatePresent,
			wantExtension: StatePresent,
			wantVersion:   "1.2.3",
			wantEnabled:   boolPointer(true),
		},
		{
			name: "registered extension in read-only bundle",
			setup: func(t *testing.T, home string) {
				t.Helper()
				plantClaudeDesktopExtension(t, home, `{"version":"1.2.3"}`, `{"isEnabled":true,"userConfig":{}}`)
			},
			wantDesktop:    StatePresent,
			wantExtension:  StatePresent,
			wantVersion:    "1.2.3",
			wantEnabled:    boolPointer(true),
			readOnlyBundle: true,
		},
		{
			name: "extension directory absent",
			setup: func(t *testing.T, home string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(home, "Library/Application Support/Claude"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			wantDesktop:   StatePresent,
			wantExtension: StateAbsent,
		},
		{
			name: "settings registration without bundle",
			setup: func(t *testing.T, home string) {
				t.Helper()
				root := filepath.Join(home, "Library/Application Support/Claude")
				settings := filepath.Join(root, "Claude Extensions Settings", extensionID+".json")
				if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(settings, []byte(`{"isEnabled":true}`), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantDesktop:      StatePresent,
			wantExtension:    StateAbsent,
			wantNoteContains: "settings registration exists",
		},
		{
			name:          "Claude Desktop absent",
			setup:         func(*testing.T, string) {},
			wantDesktop:   StateAbsent,
			wantExtension: StateAbsent,
		},
		{
			name: "stale bundle is unmarked",
			setup: func(t *testing.T, home string) {
				t.Helper()
				plantClaudeDesktopExtension(t, home, `{"version":"0.9.0"}`, "")
			},
			wantDesktop:      StatePresent,
			wantExtension:    StateAbsent,
			wantVersion:      "0.9.0",
			wantNoteContains: "inferred registration mark",
		},
		{
			name: "registered extension disabled",
			setup: func(t *testing.T, home string) {
				t.Helper()
				plantClaudeDesktopExtension(t, home, `{"version":"1.2.3"}`, `{"isEnabled":false}`)
			},
			wantDesktop:   StatePresent,
			wantExtension: StatePresent,
			wantVersion:   "1.2.3",
			wantEnabled:   boolPointer(false),
		},
		{
			name: "settings omit isEnabled",
			setup: func(t *testing.T, home string) {
				t.Helper()
				plantClaudeDesktopExtension(t, home, `{"version":"1.2.3"}`, `{}`)
			},
			wantDesktop:      StatePresent,
			wantExtension:    StateUnknown,
			wantVersion:      "1.2.3",
			wantNoteContains: "omit isEnabled",
		},
		{
			name: "manifest missing version retains isEnabled",
			setup: func(t *testing.T, home string) {
				t.Helper()
				plantClaudeDesktopExtension(t, home, `{}`, `{"isEnabled":true}`)
			},
			wantDesktop:      StatePresent,
			wantExtension:    StateUnavailable,
			wantEnabled:      boolPointer(true),
			wantNoteContains: "has no version",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			tc.setup(t, home)
			if tc.readOnlyBundle {
				bundle := filepath.Join(home, "Library/Application Support/Claude/Claude Extensions", extensionID)
				if err := os.Chmod(bundle, 0o500); err != nil {
					t.Fatalf("make extension bundle read-only: %v", err)
				}
				t.Cleanup(func() {
					if err := os.Chmod(bundle, 0o755); err != nil {
						t.Errorf("restore extension bundle permissions: %v", err)
					}
				})
			}
			env := testEnv(t, home, nil, nil)
			env.OS = "darwin"
			before := snapshotDesktopTree(t, home)
			d, err := Detect(env)
			if err != nil {
				t.Fatal(err)
			}
			after := snapshotDesktopTree(t, home)
			if !reflect.DeepEqual(after, before) {
				t.Errorf("Detect changed Desktop fixture home:\n before: %#v\n  after: %#v", before, after)
			}
			if d.ClaudeDesktop == nil {
				t.Fatal("ClaudeDesktop = nil; detect must report the Desktop surface")
			}
			if d.ClaudeDesktop.State != tc.wantDesktop {
				t.Errorf("Desktop state = %q, want %q", d.ClaudeDesktop.State, tc.wantDesktop)
			}
			got := d.ClaudeDesktop.Extension
			if got.State != tc.wantExtension {
				t.Errorf("extension state = %q, want %q", got.State, tc.wantExtension)
			}
			if got.Version != tc.wantVersion {
				t.Errorf("extension version = %q, want %q", got.Version, tc.wantVersion)
			}
			if !sameBoolPointer(got.IsEnabled, tc.wantEnabled) {
				t.Errorf("extension isEnabled = %v, want %v", got.IsEnabled, tc.wantEnabled)
			}
			if tc.wantNoteContains != "" && !strings.Contains(strings.Join(d.ClaudeDesktop.Notes, "\n"), tc.wantNoteContains) {
				t.Errorf("Desktop notes = %v, want text %q", d.ClaudeDesktop.Notes, tc.wantNoteContains)
			}
		})
	}
}

func TestDetectClaudeDesktopIsUnknownOnUnmeasuredPlatform(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	env.OS = "windows"
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	if d.Platform.OS != "windows" {
		t.Fatalf("platform OS = %q, want windows", d.Platform.OS)
	}
	if runtime.GOOS != "windows" {
		if h := hostByID(t, d, "codex"); h.SandboxMode != "" {
			t.Fatalf("injected platform changed host-specific sandbox detection: %+v", h)
		}
	}
	if d.ClaudeDesktop == nil || d.ClaudeDesktop.State != StateUnknown || d.ClaudeDesktop.Extension.State != StateUnknown {
		t.Fatalf("Desktop detection = %+v, want desktop and extension unknown on an unmeasured platform", d.ClaudeDesktop)
	}
}

func boolPointer(v bool) *bool { return &v }

func sameBoolPointer(got, want *bool) bool {
	if got == nil || want == nil {
		return got == want
	}
	return *got == *want
}

func TestDetectGoToolchainBelowFloorIsStale(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home,
		map[string]string{"go": "/usr/local/bin/go"},
		map[string]string{"/usr/local/bin/go": "go1.21.5\n"})
	env.GoFloor = "1.24"
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	if d.GoToolchain.State != StateStale {
		t.Fatalf("go toolchain state = %q, want stale below the floor", d.GoToolchain.State)
	}
	if d.GoToolchain.Version != "1.21.5" {
		t.Errorf("go version = %q, want 1.21.5", d.GoToolchain.Version)
	}
}

func TestDetectGoToolchainAtFloorIsPresent(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home,
		map[string]string{"go": "/usr/local/bin/go"},
		map[string]string{"/usr/local/bin/go": "go1.24.6\n"})
	env.GoFloor = "1.24"
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	if d.GoToolchain.State != StatePresent {
		t.Fatalf("go toolchain state = %q, want present at 1.24.6 against a 1.24 floor", d.GoToolchain.State)
	}
}

func TestDetectRuntimeThatWillNotAnswer(t *testing.T) {
	home := t.TempDir()
	d, err := Detect(testEnv(t, home,
		map[string]string{"peer": "/usr/local/bin/peer"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if d.Runtime.State != StateUnavailable {
		t.Fatalf("runtime state = %q, want unavailable for a peer that will not run `version --json`", d.Runtime.State)
	}
	if d.Runtime.Path != "/usr/local/bin/peer" {
		t.Errorf("runtime path = %q; a broken binary's location is the first thing an operator needs", d.Runtime.Path)
	}
}

func TestDetectRuntimeVersion(t *testing.T) {
	home := t.TempDir()
	d, err := Detect(testEnv(t, home,
		map[string]string{"peer": "/usr/local/bin/peer"},
		map[string]string{"/usr/local/bin/peer": `{"version":"v0.30.0","commit":"abc1234","dirty":false}`}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Runtime.State != StatePresent || d.Runtime.Version != "v0.30.0" {
		t.Fatalf("runtime = %+v, want present at v0.30.0", d.Runtime)
	}
}

func TestDetectDefaultProbesNoHostCLI(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude", "codex": "/usr/bin/codex"},
		map[string]string{"/usr/bin/claude": "2.1.238", "/usr/bin/codex": "0.154.0"})
	env.Probe = false
	env.Run = func(name string, args ...string) ([]byte, error) {
		t.Fatalf("detect ran %s %v without --probe; the default must execute no host CLI", name, args)
		return nil, nil
	}

	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"claude", "codex"} {
		h := hostByID(t, d, id)
		if h.State != StatePresent {
			t.Errorf("%s state = %q, want present from PATH lookup alone", id, h.State)
		}
		if h.Version != "not probed" {
			t.Errorf("%s version = %q, want %q", id, h.Version, "not probed")
		}
		if h.BridgeRegistration != pluginpkg.RegistrationUnknown {
			t.Errorf("%s registration = %q, want unknown when not probed", id, h.BridgeRegistration)
		}
		foundNote := false
		for _, n := range h.Notes {
			if strings.Contains(n, "not probed") {
				foundNote = true
			}
		}
		if !foundNote {
			t.Errorf("%s notes = %v, want a note explaining it was not probed", id, h.Notes)
		}
	}
}
