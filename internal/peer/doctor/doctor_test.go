package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/pricing"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

func fixtureDeps(t *testing.T) (Dependencies, map[string]string) {
	t.Helper()
	root := t.TempDir()
	paths := map[string]string{}
	for _, name := range []string{"codex", "agy", "claude"} {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte("OFFLINE FAKE NOT EXECUTABLE CODE"), 0755); err != nil {
			t.Fatal(err)
		}
		if name == "agy" {
			p, _ = filepath.EvalSymlinks(p)
		}
		paths[name] = p
	}
	return Dependencies{Getenv: func(k string) string {
		if k == "HOME" || k == "XDG_CONFIG_HOME" {
			return root
		}
		return ""
	}, Home: func() (string, error) { return root, nil }, WSLInfo: func() wsl.Info { return wsl.Info{} }, LookPath: func(name string) (string, error) {
		p, ok := paths[name]
		if !ok {
			return "", os.ErrNotExist
		}
		return p, nil
	}, Stat: func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }, Platform: runtime.GOOS,
		GeminiFence:  func(string) gemini.FenceCheck { return gemini.FenceCheck{Verified: true} },
		GeminiSignIn: func(context.Context, string, string) error { return nil }}, paths
}

func fullyMeasuredFixturePlatform() string {
	if runtime.GOOS == "windows" {
		return "darwin"
	}
	return runtime.GOOS
}

func jsonFixtureString(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func requireDoctorSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}
func TestCollectInjectedEvidenceNoSecretsAndFixedArguments(t *testing.T) {
	d, paths := fixtureDeps(t)
	d.Platform = fullyMeasuredFixturePlatform()
	pinnedAgy := gemini.CheckAgyVersionFor("", d.Platform).Pin
	calls := []string{}
	d.Probe = func(ctx context.Context, p string, args ...string) (string, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > ProbeTimeout {
			t.Fatal("probe lacks bounded deadline")
		}
		calls = append(calls, filepath.Base(p)+" "+strings.Join(args, " "))
		switch filepath.Base(p) + " " + strings.Join(args, " ") {
		case "codex --version":
			return "codex-cli 0.154.0", nil
		case "codex login status":
			return "Logged in using ChatGPT", nil
		case "agy --version":
			return "agy " + pinnedAgy, nil
		case "agy models":
			return gemini.DefaultModel + "\tGemini default\n", nil
		case "claude --version":
			return "2.1.1 (Claude Code)", nil
		case "claude auth status":
			return `{"loggedIn":true,"authMethod":"claude.ai","secret":"MUST_NOT_LEAK"}`, nil
		default:
			t.Fatal("unexpected/model/login command", p, args)
			return "", nil
		}
	}
	home, _ := d.Home()
	geminiPreflightHome, geminiPreflightVersion := "", ""
	d.GeminiSignIn = func(ctx context.Context, gotHome, gotVersion string) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("gemini preflight lacks bounded deadline")
		}
		geminiPreflightHome = gotHome
		geminiPreflightVersion = gotVersion
		return nil
	}
	r := Collect(context.Background(), d)
	if !r.Ready || geminiPreflightHome != home || geminiPreflightVersion != pinnedAgy || len(r.Seats) != len(seats.Default().Names()) {
		t.Fatal(r, geminiPreflightHome, geminiPreflightVersion)
	}
	wantPaths := map[string]string{"codex": paths["codex"], "gemini": paths["agy"], "claude": paths["claude"]}
	for _, seat := range r.Seats {
		want, configured := wantPaths[seat.Seat]
		if !configured {
			if seat.Status != "not installed" {
				t.Fatal(seat)
			}
			continue
		}
		if seat.Seat == "gemini" {
			if seat.Status != "ready" || seat.HonorReason != "" || seat.Warning != "" || seat.Executable != want || seat.Source != "PATH" {
				t.Fatal(seat)
			}
			continue
		}
		if seat.Status != "ready" || seat.Fix != "" || seat.Executable != want || seat.Source != "from PATH" {
			t.Fatal(seat)
		}
		if !strings.Contains(seat.Caveat, "token validity and provider availability unchecked") || strings.Contains(seat.Note, "token validity and provider availability unchecked") {
			t.Fatalf("caveat must be structured for %s: %+v", seat.Seat, seat)
		}
	}
	if !strings.Contains(r.Seats[1].Caveat, "credential descriptor presence only") || !strings.Contains(r.Seats[1].Caveat, "provider availability unchecked") {
		t.Fatal("presence elevated to availability")
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "MUST_NOT_LEAK") {
		t.Fatal("auth output leaked")
	}
	want := []string{"codex --version", "codex login status", "agy --version", "agy models", "claude --version", "claude auth status"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatal(calls)
	}
}

func TestCollectLinuxSeatIntegrityWordingSaysDetect(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Platform = "linux"
	d.Roster = []string{"codex"}
	d.Probe = func(_ context.Context, _ string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "--version":
			return "codex-cli 0.154.0", nil
		case "login status":
			return "Logged in using ChatGPT", nil
		default:
			t.Fatalf("unexpected Codex doctor probe %q", args)
			return "", nil
		}
	}
	report := Collect(context.Background(), d)
	if len(report.Seats) != 1 {
		t.Fatalf("doctor seats = %+v", report.Seats)
	}
	note := report.Seats[0].Note
	if !strings.Contains(note, "detect changed agent bytes") || strings.Contains(strings.ToLower(note), "prevent") {
		t.Fatalf("Linux doctor integrity wording = %q, want detect-only language", note)
	}
	raw, err := json.Marshal(report)
	if err != nil || !strings.Contains(string(raw), "detect changed agent bytes") {
		t.Fatalf("doctor JSON omits detect-only integrity wording: %s, %v", raw, err)
	}
}

func TestCollectWSLReportsInteropBoundaryAndCodexCaveat(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Platform = "linux"
	d.Roster = []string{"codex"}
	d.WSLInfo = func() wsl.Info { return wsl.Info{Detected: true, DistroName: "Ubuntu-24.04", InteropBinfmtFlags: "PF"} }
	d.Probe = func(_ context.Context, _ string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "--version":
			return "codex-cli 0.154.0", nil
		case "login status":
			return "Logged in using ChatGPT", nil
		default:
			t.Fatalf("unexpected Codex doctor probe %q", args)
			return "", nil
		}
	}
	report := Collect(context.Background(), d)
	if report.Platform != "WSL2 (distro Ubuntu-24.04)" || !strings.Contains(report.PlatformNote, "masks /run/WSL") ||
		strings.Contains(report.PlatformNote, "plus /init") || !strings.Contains(report.PlatformNote, "ineffective") {
		t.Fatalf("WSL platform report = %#v", report)
	}
	if len(report.Seats) != 1 || !strings.Contains(report.Seats[0].Caveat, "Codex owns its Linux bubblewrap") {
		t.Fatalf("Codex WSL caveat = %#v", report.Seats)
	}
}

func TestCollectRefusesWindowsSideSeatBeforeDoctorProbes(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Platform = "linux"
	d.Roster = []string{"codex"}
	d.WSLInfo = func() wsl.Info { return wsl.Info{Detected: true} }
	target := filepath.Join(t.TempDir(), "codex.exe")
	if err := os.WriteFile(target, []byte("MZ Windows fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "codex")
	requireDoctorSymlink(t, target, link)
	d.LookPath = func(string) (string, error) { return link, nil }
	d.Probe = func(_ context.Context, _ string, _ ...string) (string, error) {
		t.Fatal("doctor probed a Windows-side executable that spawn would refuse")
		return "", nil
	}
	report := Collect(context.Background(), d)
	if report.Ready || len(report.Seats) != 1 || report.Seats[0].Status != "not installed" ||
		!strings.Contains(report.Seats[0].Note, "refusing Windows-side agent binary") || strings.Contains(report.Seats[0].Note, "\n") ||
		report.Seats[0].Executable != link || report.Seats[0].Fix != "install the Linux build inside the distro" {
		t.Fatalf("Windows-side WSL doctor result = %#v", report)
	}
}

func TestWSLSeatCaveatsNameUnwrappedModes(t *testing.T) {
	for seat, want := range map[string]string{
		"codex":   "owns its Linux bubblewrap",
		"claude":  "without a peer-authored bubblewrap",
		"copilot": "ask has no peer-authored interop confinement",
	} {
		if got := wslSeatCaveat(seat); !strings.Contains(got, want) {
			t.Fatalf("WSL caveat for %s = %q, want %q", seat, got, want)
		}
	}
	if got := wslSeatCaveat("gemini"); got != "" {
		t.Fatalf("Gemini WSL caveat = %q, want empty because both modes use peer bwrap", got)
	}
}

func TestCollectClaudeWindowsDriftNamesWindowsMeasurement(t *testing.T) {
	windowsPin, _, _ := claude.MeasurementFor("windows")
	parts := strings.Split(windowsPin, ".")
	if len(parts) != 3 {
		t.Fatalf("Windows Claude measurement %q is not a three-part version", windowsPin)
	}
	patch, err := strconv.Atoi(parts[2])
	if err != nil {
		t.Fatalf("Windows Claude patch %q: %v", parts[2], err)
	}
	installed := strings.Join(parts[:2], ".") + "." + strconv.Itoa(patch+1)
	d, paths := fixtureDeps(t)
	d.Platform = "windows"
	d.Roster = []string{"claude"}
	getenv := d.Getenv
	d.Getenv = func(key string) string {
		if key == "USER" {
			return "fixture-user"
		}
		return getenv(key)
	}
	d.Probe = func(_ context.Context, path string, args ...string) (string, error) {
		switch filepath.Base(path) + " " + strings.Join(args, " ") {
		case "claude --version":
			return installed + " (Claude Code)", nil
		case "claude auth status":
			return `{"loggedIn":true,"authMethod":"claude.ai"}`, nil
		default:
			t.Fatalf("unexpected Windows Claude doctor probe %q %q", path, args)
			return "", nil
		}
	}

	report := Collect(context.Background(), d)
	if len(report.Seats) != 1 {
		t.Fatalf("doctor seats = %+v", report.Seats)
	}
	v, date, platform := claude.MeasurementFor("windows")
	want := "installed claude CLI " + installed + " is newer than measured claude CLI " + v + "; fence claims stand unchanged (measured " + date + " on " + platform + ")"
	seat := report.Seats[0]
	if seat.Status != "ready" || !seat.ClaimsUnmeasured || !strings.HasPrefix(seat.Note, want) || !strings.Contains(seat.Note, "runtime agent-integrity posture on this platform") || seat.Executable != paths["claude"] {
		t.Fatalf("Windows Claude doctor report = %+v, want note %q", seat, want)
	}
}

func TestCollectWarnsForOlderDesktopAndMCPPeerBinaries(t *testing.T) {
	root := t.TempDir()
	current := filepath.Join(root, "bin", "peer")
	desktop := filepath.Join(root, "old", "desktop-peer")
	desktopMCP := filepath.Join(root, "old", "desktop-mcp-peer")
	codex := filepath.Join(root, "old", "codex-peer")
	desktopRoot := filepath.Join(root, "Library/Application Support/Claude")
	settings := filepath.Join(desktopRoot, "Claude Extensions Settings", "local.mcpb.peerrobots.peer.json")
	manifest := filepath.Join(desktopRoot, "Claude Extensions", "local.mcpb.peerrobots.peer", "manifest.json")
	manualMCP := filepath.Join(desktopRoot, "claude_desktop_config.json")
	codexConfig := filepath.Join(root, ".codex", "config.toml")
	for path, contents := range map[string]string{
		manifest:    `{"name":"peer","server":{"mcp_config":{"command":"node"}}}`,
		settings:    `{"isEnabled":true,"userConfig":{"peer_path":` + jsonFixtureString(t, desktop) + `}}`,
		manualMCP:   `{"mcpServers":{"peer":{"command":` + jsonFixtureString(t, desktopMCP) + `,"args":["mcp-serve"]}}}`,
		codexConfig: `[mcp_servers."peer"]` + "\n" + `command = '` + codex + `'` + "\n" + `args = ["mcp-serve"]`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	versions := map[string]string{desktop: "v1.0.0", desktopMCP: "v1.1.0", codex: "v1.2.0"}
	var probes []string
	report := Collect(context.Background(), Dependencies{
		Home:           func() (string, error) { return root, nil },
		Getenv:         func(string) string { return "" },
		Platform:       "darwin",
		Roster:         []string{},
		PeerCLIPath:    func() (string, error) { return current, nil },
		PeerCLIVersion: "v2.0.0",
		Probe: func(_ context.Context, path string, args ...string) (string, error) {
			if strings.Join(args, " ") != "version --json" {
				t.Fatalf("version probe args = %q", args)
			}
			probes = append(probes, path)
			return `{"version":"` + versions[path] + `"}`, nil
		},
	})

	if report.PeerWarnings == nil || len(report.PeerWarnings) != 3 {
		t.Fatalf("peer warnings = %+v, want all three registered older peers", report.PeerWarnings)
	}
	got := map[string]PeerWarning{}
	for _, warning := range report.PeerWarnings {
		got[warning.Surface] = warning
		if warning.CLIExecutable != current || warning.CLIVersion != "v2.0.0" {
			t.Fatalf("warning omits the CLI path/version: %+v", warning)
		}
		if warning.ConfigPath == "" || warning.Executable == "" || warning.Version == "" {
			t.Fatalf("warning omits registered evidence: %+v", warning)
		}
		if warning.Comparison != "older" || warning.Reason != "" {
			t.Fatalf("warning comparison = %+v", warning)
		}
	}
	for surface, want := range map[string]string{
		"Claude Desktop extension": desktop,
		"Claude Desktop MCP":       desktopMCP,
		"Codex MCP":                codex,
	} {
		if got[surface].Executable != want || got[surface].Version != versions[want] {
			t.Errorf("%s warning = %+v, want %s (%s)", surface, got[surface], want, versions[want])
		}
	}
	if !reflect.DeepEqual(probes, []string{desktop, desktopMCP, codex}) {
		t.Errorf("probed %v, want only registered peer binaries", probes)
	}
	setupSource, err := os.ReadFile(filepath.Join("..", "setup", "detect.go"))
	if err != nil || !strings.Contains(string(setupSource), `claudeDesktopPeerExtensionID = "local.mcpb.peerrobots.peer"`) {
		t.Fatalf("Desktop registration id is not shared with setup: %v", err)
	}
	manifestSource, err := os.ReadFile(filepath.Join("..", "..", "..", "integrations", "claude-desktop", "manifest.json"))
	if err != nil || !strings.Contains(string(manifestSource), `"peer_path"`) || !strings.Contains(string(manifestSource), `"mcp_config"`) {
		t.Fatalf("Desktop manifest no longer declares the peer path/default command: %v", err)
	}
	codexSource, err := os.ReadFile(filepath.Join("..", "..", "..", "integrations", "codex", "marketplace", "peer", ".mcp.json"))
	if err != nil || !strings.Contains(string(codexSource), `"command": "peer"`) || !strings.Contains(string(codexSource), `"mcp-serve"`) {
		t.Fatalf("Codex registration template drifted: %v", err)
	}
}

func TestCollectRegisteredPeerComparisonBoundariesAndUnverifiedPaths(t *testing.T) {
	root := t.TempDir()
	current := filepath.Join(root, "bin", "peer")
	peer := filepath.Join(root, "bin", "registered-peer")
	settings := filepath.Join(root, "Library/Application Support/Claude", "Claude Extensions Settings", "local.mcpb.peerrobots.peer.json")
	manifest := filepath.Join(root, "Library/Application Support/Claude", "Claude Extensions", "local.mcpb.peerrobots.peer", "manifest.json")
	manual := filepath.Join(root, "Library/Application Support/Claude", "claude_desktop_config.json")
	codexHome := filepath.Join(root, "codex-home")
	codexConfig := filepath.Join(codexHome, "config.toml")
	write := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(manifest, `{"server":{"mcp_config":{"command":"peer"}}}`)

	tests := []struct {
		name           string
		cliVersion     string
		registered     string
		settingsJSON   string
		manualJSON     string
		codexTOML      string
		lookPath       map[string]string
		probeErr       error
		wantWarnings   int
		wantComparison string
		wantReason     string
		wantProbes     int
	}{
		{"equal is current", "v2.0.0", "v2.0.0", `{"isEnabled":true,"userConfig":{"peer_path":` + jsonFixtureString(t, peer) + `}}`, "", "", nil, nil, 0, "", "", 1},
		{"newer is current", "v2.0.0", "v2.0.1", `{"isEnabled":true,"userConfig":{"peer_path":` + jsonFixtureString(t, peer) + `}}`, "", "", nil, nil, 0, "", "", 1},
		{"rc order warns", "v2.0.0-rc.2", "v2.0.0-rc.1", `{"isEnabled":true,"userConfig":{"peer_path":` + jsonFixtureString(t, peer) + `}}`, "", "", nil, nil, 1, "older", "", 1},
		{"final is newer than rc", "v2.0.0-rc.2", "v2.0.0", `{"isEnabled":true,"userConfig":{"peer_path":` + jsonFixtureString(t, peer) + `}}`, "", "", nil, nil, 0, "", "", 1},
		{"disabled extension is absent", "v2.0.0", "v1.0.0", `{"isEnabled":false,"userConfig":{"peer_path":` + jsonFixtureString(t, peer) + `}}`, "", "", nil, nil, 0, "", "", 0},
		{"Desktop default peer resolves on PATH", "v2.0.0", "v1.0.0", `{"isEnabled":true,"userConfig":{}}`, "", "", map[string]string{"peer": peer}, nil, 1, "older", "", 1},
		{"bare MCP peer resolves on PATH", "v2.0.0", "v1.0.0", "", `{"mcpServers":{"peer":{"command":"peer","args":["mcp-serve"]}}}`, "", map[string]string{"peer": peer}, nil, 1, "older", "", 1},
		{"unresolved bare MCP peer is visible", "v2.0.0", "v1.0.0", "", `{"mcpServers":{"peer":{"command":"peer","args":["mcp-serve"]}}}`, "", nil, nil, 1, "incomparable", "could not be resolved", 0},
		{"CODEX_HOME overrides home", "v2.0.0", "v1.0.0", "", "", `[mcp_servers]\npeer = { command = '` + peer + `', args = ['mcp-serve'] }`, nil, nil, 1, "older", "", 1},
		{"failed probe is visible", "v2.0.0", "v1.0.0", `{"isEnabled":true,"userConfig":{"peer_path":` + jsonFixtureString(t, peer) + `}}`, "", "", nil, os.ErrPermission, 1, "incomparable", "probe failed", 1},
		{"unstamped current peer is visible", "development", "v1.0.0", `{"isEnabled":true,"userConfig":{"peer_path":` + jsonFixtureString(t, peer) + `}}`, "", "", nil, nil, 1, "incomparable", "unstamped", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{settings, manual, codexConfig} {
				_ = os.Remove(path)
			}
			if tc.settingsJSON != "" {
				write(settings, tc.settingsJSON)
			}
			if tc.manualJSON != "" {
				write(manual, tc.manualJSON)
			}
			if tc.codexTOML != "" {
				write(codexConfig, strings.ReplaceAll(tc.codexTOML, `\n`, "\n"))
			}
			probes := 0
			report := Collect(context.Background(), Dependencies{
				Home: func() (string, error) { return root, nil },
				Getenv: func(key string) string {
					if key == "CODEX_HOME" {
						return codexHome
					}
					return ""
				},
				Platform:       "darwin",
				Roster:         []string{},
				PeerCLIPath:    func() (string, error) { return current, nil },
				PeerCLIVersion: tc.cliVersion,
				LookPath: func(command string) (string, error) {
					if path, ok := tc.lookPath[command]; ok {
						return path, nil
					}
					return "", os.ErrNotExist
				},
				Probe: func(_ context.Context, path string, args ...string) (string, error) {
					probes++
					if path != peer || strings.Join(args, " ") != "version --json" {
						t.Fatalf("probe = %q %q", path, args)
					}
					if tc.probeErr != nil {
						return "", tc.probeErr
					}
					return `{"version":"` + tc.registered + `"}`, nil
				},
			})
			if len(report.PeerWarnings) != tc.wantWarnings || probes != tc.wantProbes {
				t.Fatalf("warnings=%+v probes=%d, want warnings=%d probes=%d", report.PeerWarnings, probes, tc.wantWarnings, tc.wantProbes)
			}
			if tc.wantWarnings == 1 {
				warning := report.PeerWarnings[0]
				if warning.Comparison != tc.wantComparison || !strings.Contains(warning.Reason, tc.wantReason) {
					t.Fatalf("warning=%+v", warning)
				}
			}
		})
	}
}

func TestReadConfigFileChecksSizeBeforeReading(t *testing.T) {
	called := false
	deps := Dependencies{
		ConfigStat: func(string) (os.FileInfo, error) { return oversizedFileInfo{}, nil },
		ReadFile:   func(string) ([]byte, error) { called = true; return nil, nil },
	}
	if _, err := readConfigFile(defaults(deps), "oversized.toml"); err != errConfigTooLarge || called {
		t.Fatalf("readConfigFile err=%v called=%v", err, called)
	}
}

type oversizedFileInfo struct{}

func (oversizedFileInfo) Name() string       { return "oversized.toml" }
func (oversizedFileInfo) Size() int64        { return CaptureBytes + 1 }
func (oversizedFileInfo) Mode() os.FileMode  { return 0 }
func (oversizedFileInfo) ModTime() time.Time { return time.Time{} }
func (oversizedFileInfo) IsDir() bool        { return false }
func (oversizedFileInfo) Sys() any           { return nil }

func TestCollectPeerWarningsNeverAffectReady(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "bin", "codex")
	registered := filepath.Join(root, "bin", "peer-old")
	codexHome := filepath.Join(root, "codex-home")
	config := filepath.Join(codexHome, "config.toml")
	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`[mcp_servers.peer]`+"\n"+`command = `+strconv.Quote(registered)+"\n"+`args = ["mcp-serve"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	report := Collect(context.Background(), Dependencies{
		Roster: []string{"codex"}, Home: func() (string, error) { return root, nil },
		Getenv: func(key string) string {
			if key == "CODEX_HOME" {
				return codexHome
			}
			return ""
		},
		LookPath:       func(string) (string, error) { return codex, nil },
		PeerCLIPath:    func() (string, error) { return filepath.Join(root, "bin", "peer"), nil },
		PeerCLIVersion: "v2.0.0",
		Probe: func(_ context.Context, path string, args ...string) (string, error) {
			switch filepath.Base(path) + " " + strings.Join(args, " ") {
			case "peer-old version --json":
				return `{"version":"v1.0.0"}`, nil
			case "codex --version":
				return "codex-cli 0.154.0", nil
			case "codex login status":
				return "Logged in using ChatGPT", nil
			default:
				t.Fatalf("unexpected probe %q %q", path, args)
				return "", nil
			}
		},
	})
	if !report.Ready || len(report.PeerWarnings) != 1 || report.PeerWarnings[0].Comparison != "older" {
		t.Fatalf("registration advisory changed readiness: %+v", report)
	}
}

func TestCollectGeminiDescriptorPreflightReportsSignedOut(t *testing.T) {
	d, paths := fixtureDeps(t)
	d.Roster = []string{"gemini"}
	d.Platform = fullyMeasuredFixturePlatform()
	pinnedAgy := gemini.CheckAgyVersionFor("", d.Platform).Pin
	d.Probe = func(_ context.Context, path string, args ...string) (string, error) {
		switch filepath.Base(path) + " " + strings.Join(args, " ") {
		case "agy --version":
			return "agy " + pinnedAgy, nil
		case "agy models":
			return gemini.DefaultModel + "\n", nil
		default:
			return "", errors.New("unexpected probe")
		}
	}
	signedIn := true
	d.GeminiSignIn = func(context.Context, string, string) error {
		if signedIn {
			return nil
		}
		return &driver.SignInError{Seat: "gemini", Code: driver.SignInNotSignedIn, Message: "fixture keychain link absent"}
	}

	ready := Collect(context.Background(), d)
	if !ready.Ready || len(ready.Seats) != 1 || ready.Seats[0].Status != "ready" || ready.Seats[0].Executable != paths["agy"] {
		t.Fatalf("ready report = %+v", ready)
	}
	signedIn = false
	signedOut := Collect(context.Background(), d)
	if signedOut.Ready || len(signedOut.Seats) != 1 || signedOut.Seats[0].Status != "not signed in" {
		t.Fatalf("signed-out report = %+v", signedOut)
	}
}

func TestCollectGeminiDoesNotUseStaleCredentialLayout(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Roster = []string{"gemini"}
	d.Platform = "darwin"
	d.GeminiSignIn = nil
	d.GeminiKeychainProbe = func(context.Context, []string, string) error {
		t.Fatal("the stale 1.5.30 descriptor test must stop at its absent 1.5.32 marker before probing a Keychain")
		return nil
	}
	home, err := d.Home()
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("stale legacy credential"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.Probe = func(_ context.Context, path string, args ...string) (string, error) {
		switch filepath.Base(path) + " " + strings.Join(args, " ") {
		case "agy --version":
			return "agy 1.5.32", nil
		case "agy models":
			return gemini.DefaultModel + "\n", nil
		default:
			return "", errors.New("unexpected probe")
		}
	}

	report := Collect(context.Background(), d)
	if report.Ready || len(report.Seats) != 1 || report.Seats[0].Status != "not signed in" {
		t.Fatalf("1.5.32 doctor report accepted stale 1.5.30 layout: %+v", report)
	}
}

func TestCollectGemini1532RequiresMarkerAndKeychainDescriptor(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Roster = []string{"gemini"}
	d.Platform = "darwin"
	d.GeminiSignIn = nil
	home, err := d.Home()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, ".gemini", "antigravity-unified-session")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	keychainPresent := true
	probedService := ""
	d.GeminiKeychainProbe = func(_ context.Context, env []string, service string) error {
		probedService = service
		if !strings.Contains(strings.Join(env, "\n"), "HOME="+home) {
			t.Fatalf("doctor Keychain probe did not use its resolved home: %v", env)
		}
		if !keychainPresent {
			return errors.New("fixture Keychain item absent")
		}
		return nil
	}
	d.Probe = func(_ context.Context, path string, args ...string) (string, error) {
		switch filepath.Base(path) + " " + strings.Join(args, " ") {
		case "agy --version":
			return "agy 1.5.32", nil
		case "agy models":
			return gemini.DefaultModel + "\n", nil
		default:
			return "", errors.New("unexpected probe")
		}
	}

	report := Collect(context.Background(), d)
	if !report.Ready || len(report.Seats) != 1 || report.Seats[0].Status != "ready" {
		t.Fatalf("1.5.32 doctor report with marker and Keychain item = %+v, want ready", report)
	}
	if probedService != "gemini/antigravity-unified" {
		t.Fatalf("doctor Keychain service = %q, want gemini/antigravity-unified", probedService)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	report = Collect(context.Background(), d)
	if report.Ready || report.Seats[0].Status != "not signed in" || !strings.Contains(report.Seats[0].Fix, "missing marker file .gemini/antigravity-unified-session") {
		t.Fatalf("1.5.32 doctor report without marker = %+v, want marker-specific not-signed-in fix", report)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	keychainPresent = false
	report = Collect(context.Background(), d)
	if report.Ready || report.Seats[0].Status != "not signed in" || !strings.Contains(report.Seats[0].Fix, "missing Keychain item service gemini, account antigravity-unified") {
		t.Fatalf("1.5.32 doctor report without Keychain item = %+v, want Keychain-specific not-signed-in fix", report)
	}
}

func TestCollectCodexStatusPinsTheSameConfiguredHomeAsTheLeg(t *testing.T) {
	d, paths := fixtureDeps(t)
	d.Roster = []string{"codex"}
	d.Getenv = func(key string) string {
		if key == "CODEX_HOME" {
			return "/scoped/codex-home"
		}
		return ""
	}
	d.Probe = func(_ context.Context, _ string, args ...string) (string, error) {
		if got := strings.Join(args, " "); got == "--version" {
			return "codex-cli 0.154.0", nil
		}
		t.Fatalf("plain probe bypassed the scoped login check: %v", args)
		return "", nil
	}
	var gotEnv []string
	d.ProbeScoped = func(_ context.Context, env []string, path string, args ...string) (string, error) {
		if path != paths["codex"] || strings.Join(args, " ") != "login status" {
			t.Fatalf("scoped probe = %q %q", path, args)
		}
		gotEnv = env
		return "Logged in using ChatGPT", nil
	}
	s := Collect(context.Background(), d).Seats[0]
	if s.Status != "ready" || !strings.Contains(strings.Join(gotEnv, "\n"), "CODEX_HOME=/scoped/codex-home") {
		t.Fatalf("Codex scoped status = seat=%+v env=%v", s, gotEnv)
	}
}

func TestCollectClaudeNamesTheSignInItWillUse(t *testing.T) {
	const token, apiKey = "sk-ant-oat01-planted-planted-planted", "sk-ant-api03-planted-planted-planted"
	for value, want := range map[string]string{token: "signs in with CLAUDE_CODE_OAUTH_TOKEN, even if you also ran", apiKey: "peer ignored CLAUDE_CODE_OAUTH_TOKEN", "": ""} {
		d, paths := fixtureDeps(t)
		delete(paths, "codex")
		delete(paths, "agy")
		getenv := d.Getenv
		d.Getenv = func(name string) string {
			if name == "USER" {
				return "tester"
			}
			return getenv(name)
		}
		d.Environ = func() []string { return []string{"PATH=/bin", "USER=tester", "CLAUDE_CODE_OAUTH_TOKEN=" + value} }
		d.Probe = func(context.Context, string, ...string) (string, error) { return "2.1.0 (Claude Code)", nil }
		d.ProbeScoped = func(_ context.Context, env []string, _ string, _ ...string) (string, error) {
			if got := strings.Contains(strings.Join(env, "\n"), "planted"); got != (value == token) {
				t.Errorf("%q reached the status check: %t", value, got)
			}
			return `{"loggedIn":true,"authMethod":"oauth_token"}`, nil
		}
		report := Collect(context.Background(), d)
		for _, s := range report.Seats {
			if s.Seat != "claude" {
				continue
			}
			if s.Status != "ready" || !strings.Contains(s.SignIn, want) || (s.SignIn == "") != (want == "") || !strings.Contains(s.Note, s.SignIn) {
				t.Errorf("%q: %+v", value, s)
			}
		}
		if raw, _ := json.Marshal(report); strings.Contains(string(raw), "planted") {
			t.Errorf("the report repeats the value: %s", raw)
		}
	}
}

func TestCollectGeminiModelAvailability(t *testing.T) {
	const sameFamilyAlternative = "gemini-5-hydrogen-medium"
	const sameEffortAlternative = "gemini-4-helium-medium"
	const alternativeOne = "gemini-4-flash-low"
	const alternativeTwo = "gemini-4-pro-high"
	const fifthAlternative = "gemini-4-nano-low"
	for _, tc := range []struct {
		name         string
		env          map[string]string
		models       string
		probeErr     error
		platform     string
		wantStatus   string
		wantWarning  string
		wantNote     string
		wantFix      string
		wantPriorFix string
		wantNoModels bool
	}{
		{
			name:       "present leaves ready evidence unchanged",
			models:     gemini.DefaultModel + "\tGemini default\n",
			wantStatus: "ready",
		},
		{
			name:       "the default follows the catalog",
			models:     "gemini-4-neon-medium\tGemini Neon (Medium)\n" + sameEffortAlternative + "\tGemini Helium (Medium)\n",
			wantStatus: "ready",
		},
		{
			name:        "absent marks not ready and offers catalog alternatives",
			env:         map[string]string{"PEER_MODEL_GEMINI": gemini.DefaultModel},
			models:      alternativeOne + "\tGemini Flash (Low)\n" + sameEffortAlternative + "\tGemini Helium (Medium)\n" + sameFamilyAlternative + "\tGemini 5 Hydrogen (Medium)\n" + alternativeTwo + "\tGemini Pro (High)\n" + fifthAlternative + "\tGemini Nano (Low)\n",
			wantStatus:  "not ready",
			wantWarning: "agy does not offer the model peer requests for gemini (" + gemini.DefaultModel + "); `peer ask gemini` would fail at spawn",
			wantFix:     "set PEER_MODEL_GEMINI to one of: " + sameFamilyAlternative + ", " + sameEffortAlternative + ", " + alternativeOne + ", " + alternativeTwo,
		},
		{
			name:        "absent default offers unversioned catalog slugs",
			env:         map[string]string{"PEER_MODEL_GEMINI": gemini.DefaultModel},
			models:      "gemini-helium\tGemini Helium\n" + "gemini-4-carbon-high\tGemini Carbon (High)\n" + "gemini-helium-medium\tGemini Helium (Medium)\n",
			wantStatus:  "not ready",
			wantWarning: "agy does not offer the model peer requests for gemini (" + gemini.DefaultModel + "); `peer ask gemini` would fail at spawn",
			wantFix:     "set PEER_MODEL_GEMINI to one of: gemini-helium-medium, gemini-4-carbon-high",
		},
		{
			name:         "catalog absence retains fence finding and remedy",
			env:          map[string]string{"PEER_MODEL_GEMINI": gemini.DefaultModel},
			models:       sameEffortAlternative + "\tGemini Helium (Medium)\n",
			platform:     "freebsd",
			wantStatus:   "not ready",
			wantWarning:  "agy does not offer the model peer requests for gemini (" + gemini.DefaultModel + "); `peer ask gemini` would fail at spawn",
			wantNote:     "gemini's fence is measured on macOS, Linux and Windows only, not freebsd; fence limits count as not enforced (unmeasured)",
			wantPriorFix: "use gemini on macOS, Linux or Windows for an enforced fence; here treat its boundaries as unverified",
		},
		{
			name:        "namespaced override wins over the default",
			env:         map[string]string{"PEER_MODEL_GEMINI": "gemini-override"},
			models:      gemini.DefaultModel + "\tGemini default\n" + sameEffortAlternative + "\tGemini Helium (Medium)\n",
			wantStatus:  "not ready",
			wantWarning: "agy does not offer the model peer requests for gemini (gemini-override); `peer ask gemini` would fail at spawn",
			wantFix:     "set PEER_MODEL_GEMINI to one of: " + gemini.DefaultModel + ", " + sameEffortAlternative,
		},
		{
			name:        "legacy override is used when namespaced is unset",
			env:         map[string]string{"GEMINI_MODEL": "gemini-legacy"},
			models:      gemini.DefaultModel + "\tGemini default\n" + sameEffortAlternative + "\tGemini Helium (Medium)\n",
			wantStatus:  "not ready",
			wantWarning: "agy does not offer the model peer requests for gemini (gemini-legacy); `peer ask gemini` would fail at spawn",
			wantFix:     "set PEER_MODEL_GEMINI to one of: " + gemini.DefaultModel + ", " + sameEffortAlternative,
		},
		{
			name:       "probe failure keeps readiness and adds a note",
			probeErr:   os.ErrPermission,
			wantStatus: "ready",
			wantNote:   "could not list agy models; the default model is unchecked",
		},
		{
			name:         "signed-out descriptor still probes the catalog; an empty list only notes it",
			wantStatus:   "not signed in",
			wantNoModels: true,
			wantNote:     "could not list agy models; the default model is unchecked",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := fixtureDeps(t)
			d.Roster = []string{"gemini"}
			d.Platform = fullyMeasuredFixturePlatform()
			if tc.platform != "" {
				d.Platform = tc.platform
			}
			baseGetenv := d.Getenv
			d.Getenv = func(key string) string {
				if value, ok := tc.env[key]; ok {
					return value
				}
				return baseGetenv(key)
			}
			if tc.wantNoModels {
				d.GeminiSignIn = func(context.Context, string, string) error {
					return &driver.SignInError{Seat: "gemini", Code: driver.SignInNotSignedIn, Message: "fixture descriptor absent"}
				}
			}
			var calls []string
			d.Probe = func(_ context.Context, path string, args ...string) (string, error) {
				call := filepath.Base(path) + " " + strings.Join(args, " ")
				calls = append(calls, call)
				switch call {
				case "agy --version":
					return "agy " + gemini.CheckAgyVersionFor("", d.Platform).Pin, nil
				case "agy models":
					return tc.models, tc.probeErr
				default:
					t.Fatalf("unexpected probe %q", call)
					return "", nil
				}
			}

			seat := Collect(context.Background(), d).Seats[0]
			if seat.Status != tc.wantStatus || seat.Warning != tc.wantWarning || seat.Note != tc.wantNote {
				t.Fatalf("seat = %+v", seat)
			}
			if tc.wantFix == "" && strings.Contains(tc.wantWarning, "does not offer the model") &&
				(!strings.Contains(seat.Fix, "PEER_MODEL_GEMINI") || !strings.Contains(seat.Fix, sameEffortAlternative)) {
				t.Fatalf("model remedy = %q", seat.Fix)
			}
			if tc.wantFix != "" && seat.Fix != tc.wantFix {
				t.Fatalf("model remedy = %q, want %q", seat.Fix, tc.wantFix)
			}
			if tc.wantPriorFix != "" && !strings.Contains(seat.Fix, tc.wantPriorFix) {
				t.Fatalf("fence remedy was discarded: %q", seat.Fix)
			}

			if !reflect.DeepEqual(calls, []string{"agy --version", "agy models"}) {
				t.Fatalf("catalog probe calls = %v", calls)
			}
		})
	}
}
func TestCollectUnknownAndOversizedEvidenceNeverBecomesReady(t *testing.T) {
	for _, signal := range []string{"arbitrary SECRET", "Logged in using an API key: SECRET", `{"loggedIn":true,"authMethod":"claude.ai","padding":"` + strings.Repeat("X", CaptureBytes) + `"}`, `{"loggedIn":true,"authMethod":"api_key","secret":"SECRET"}`, `{"loggedIn":true}`, `malformed SECRET`} {
		d, _ := fixtureDeps(t)
		d.Probe = func(context.Context, string, ...string) (string, error) { return signal, nil }
		d.GeminiSignIn = func(context.Context, string, string) error { return errors.New("fixture descriptor unreadable") }
		r := Collect(context.Background(), d)
		if r.Ready || r.Seats[0].Status != "unknown" || r.Seats[2].Status != "unknown" || r.Seats[1].Status != "unknown" {
			t.Fatal(signal[:min(50, len(signal))], r)
		}
		raw, _ := json.Marshal(r)
		if strings.Contains(string(raw), "SECRET") || len(raw) > 6000 {
			t.Fatal("untrusted diagnostic escaped/bloated")
		}
	}
}

func TestCollectOversizedCopilotStatusNeverAuthenticates(t *testing.T) {
	d, paths := fixtureDeps(t)
	d.Platform = "darwin"
	d.Roster = []string{"copilot"}
	paths["copilot"] = filepath.Join(t.TempDir(), "copilot")
	home, err := d.Home()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".copilot"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".copilot", "config.json"), []byte(`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"login":"octo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d.Probe = func(_ context.Context, _ string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "--version":
			return "GitHub Copilot CLI 1.0.121.", nil
		default:
			t.Fatalf("unexpected unscoped Copilot probe %q", args)
			return "", nil
		}
	}
	d.ProbeScoped = func(_ context.Context, _ []string, _ string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "--help --no-auto-update":
			return "Commands:\n  status  Show signed-in account\n", nil
		case "status --no-auto-update":
			return strings.Repeat("X", CaptureBytes) + " signed in", nil
		default:
			t.Fatalf("unexpected scoped Copilot probe %q", args)
			return "", nil
		}
	}
	r := Collect(context.Background(), d)
	if r.Ready || len(r.Seats) != 1 || r.Seats[0].Status != "unknown" {
		t.Fatalf("oversized Copilot status authenticated the seat: %+v", r)
	}
}
func TestCollectMissingOptionalAndNativeHomeUncertainty(t *testing.T) {
	d, paths := fixtureDeps(t)
	delete(paths, "codex")
	delete(paths, "claude")
	d.Probe = func(context.Context, string, ...string) (string, error) { return "1.3.0", nil }
	d.Home = func() (string, error) { return "", os.ErrPermission }
	r := Collect(context.Background(), d)
	if r.Ready || r.Seats[1].Status != "unknown" || r.Seats[0].Status != "not installed" {
		t.Fatal(r)
	}
	delete(paths, "agy")
	r = Collect(context.Background(), d)
	if r.Ready {
		t.Fatal("empty installation ready")
	}
	for _, s := range r.Seats {
		if s.Status != "not installed" || s.Fix == "" {
			t.Fatal(s)
		}
	}
}
func TestCollectCancellationDiscardsLateSignals(t *testing.T) {
	d, _ := fixtureDeps(t)
	ctx, cancel := context.WithCancel(context.Background())
	d.Probe = func(context.Context, string, ...string) (string, error) {
		cancel()
		return "Logged in using ChatGPT", nil
	}
	r := Collect(ctx, d)
	if r.Ready || r.Seats[0].Status != "unknown" {
		t.Fatal("canceled probe's apparent success admitted", r)
	}
}

func pinExpiringRate(t *testing.T) string {
	t.Helper()
	const model = "fixture-expiring"
	pricing.Rates[model] = pricing.Rate{Input: 4, CachedInput: 0.4, Output: 20, AsOf: "2026-11-07", ValidUntil: "2026-11-30", Source: "fixture"}
	t.Cleanup(func() { delete(pricing.Rates, model) })
	return model
}

func TestCollectRateNoticesNeverAffectReady(t *testing.T) {
	expiring := pinExpiringRate(t)
	d, _ := fixtureDeps(t)
	d.Probe = func(context.Context, string, ...string) (string, error) { return "unrecognized", nil }
	d.Now = func() time.Time { return time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC) }
	before := Collect(context.Background(), d)
	found := false
	for _, n := range before.RateNotices {
		if n.Model == expiring && !n.Expired && n.ValidUntil == "2026-11-30" {
			found = true
		}
	}
	if !found {
		t.Fatalf("10 days before a row's rates end, doctor must announce it: %+v", before.RateNotices)
	}
	d.Now = func() time.Time { return time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC) }
	quiet := Collect(context.Background(), d)
	if quiet.Ready != before.Ready {
		t.Fatalf("rate notices changed ready: %v vs %v", quiet.Ready, before.Ready)
	}
	raw, _ := json.Marshal(quiet)
	if !strings.Contains(string(raw), `"rate_notices":[`) {
		t.Fatalf("rate_notices must always be an array in --json: %s", raw)
	}
}

func TestCollectGeminiFailsClosedOnEveryCeilingGate(t *testing.T) {
	for _, tc := range []struct {
		name        string
		platform    string
		check       gemini.FenceCheck
		wantStatus  string
		wantWarning string
		wantFix     string
	}{
		{"platform", "freebsd", gemini.FenceCheck{Verified: true}, "unknown",
			"gemini's fence is measured on macOS, Linux and Windows only, not freebsd; fence limits count as not enforced (unmeasured)",
			"use gemini on macOS, Linux or Windows for an enforced fence; here treat its boundaries as unverified"},
		{"spawn check", "darwin", gemini.FenceCheck{Reason: "the outer seatbelt wrapper could not attach"}, "not ready",
			"gemini's fence check failed on this machine; fence limits count as not enforced (unmeasured): the outer seatbelt wrapper could not attach",
			"run peer help seats --why --json and fix the check gemini's how names"},
		{"spawn outranks platform", "freebsd", gemini.FenceCheck{Reason: "the outer seatbelt wrapper could not attach"}, "not ready",
			"gemini's fence check failed on this machine; fence limits count as not enforced (unmeasured): the outer seatbelt wrapper could not attach",
			"run peer help seats --why --json and fix the check gemini's how names"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := fixtureDeps(t)
			home, _ := d.Home()
			token := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
			d.Stat = func(p string) (os.FileInfo, error) {
				if p == token {
					return fakeTokenInfo{}, nil
				}
				return nil, os.ErrNotExist
			}
			d.Platform = tc.platform
			gotHome := ""
			d.GeminiFence = func(h string) gemini.FenceCheck { gotHome = h; return tc.check }
			d.Probe = func(_ context.Context, p string, args ...string) (string, error) {
				if filepath.Base(p) == "agy" && strings.Join(args, " ") == "--version" {
					return "agy " + gemini.CheckAgyVersionFor("", d.Platform).Pin, nil
				}
				return "", os.ErrNotExist
			}
			seat := Collect(context.Background(), d).Seats[1]
			if gotHome != home {
				t.Fatalf("rehearsal got home %q, want the resolved %q", gotHome, home)
			}
			if tc.wantWarning == "" {
				if seat.Status != "ready" || seat.Warning != "" || seat.HonorReason != "" {
					t.Fatalf("measured host = %+v, want ready", seat)
				}
				return
			}
			if seat.Status != tc.wantStatus || seat.HonorReason != "unmeasured" || seat.Warning != tc.wantWarning || seat.Fix != tc.wantFix {
				t.Fatalf("gemini = %+v\nwant %s, warning %q, fix %q", seat, tc.wantStatus, tc.wantWarning, tc.wantFix)
			}
			if strings.Contains(seat.Caveat, "peer-setup does not provision agy") {
				t.Fatalf("caveat %q names the agy provisioning gap, which only a version gate has", seat.Caveat)
			}
		})
	}
}

func TestCollectGeminiOnWindowsFollowsSignIn(t *testing.T) {
	for want, signIn := range map[string]error{
		"ready":         nil,
		"not signed in": &driver.SignInError{Seat: "gemini", Code: driver.SignInNotSignedIn, Message: "fixture descriptor absent"},
	} {
		d, _ := fixtureDeps(t)
		d.Platform, d.Roster = "windows", []string{"gemini"}
		d.GeminiSignIn = func(context.Context, string, string) error { return signIn }
		d.Probe = func(_ context.Context, _ string, args ...string) (string, error) {
			if strings.Join(args, " ") == "--version" {
				return "agy " + gemini.CheckAgyVersionFor("", "windows").Pin, nil
			}
			return gemini.DefaultModel + "\tGemini default\n", nil
		}
		report := Collect(context.Background(), d)
		seat := report.Seats[0]
		if seat.Status != want || report.Ready != (signIn == nil) || seat.HonorReason != "" || seat.Warning != "" {
			t.Errorf("%s: ready=%t %+v", want, report.Ready, seat)
		}
	}
}

func TestCollectGeminiHigherGateStillNamesVersionDrift(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Platform = "freebsd"
	d.Probe = func(_ context.Context, p string, args ...string) (string, error) {
		if filepath.Base(p) == "agy" && strings.Join(args, " ") == "--version" {
			return "agy 1.2.0", nil
		}
		return "", os.ErrNotExist
	}
	d.GeminiSignIn = func(context.Context, string, string) error {
		return &driver.SignInError{Seat: "gemini", Code: driver.SignInNotSignedIn, Message: "fixture descriptor absent"}
	}
	seat := Collect(context.Background(), d).Seats[1]
	wantFix := "use gemini on macOS, Linux or Windows for an enforced fence; here treat its boundaries as unverified\n" +
		"sign in: run " + ShellCommand("freebsd", seat.Executable) + " and complete the login"
	if seat.Status != "unknown" || !strings.HasPrefix(seat.Warning, "gemini's fence is measured on macOS, Linux and Windows only") ||
		!strings.Contains(seat.Warning, "installed agy 1.2.0 is older than measured agy "+gemini.CheckAgyVersionFor("", d.Platform).Pin) ||
		seat.Fix != wantFix || strings.Contains(seat.Fix, "PEER_AGY_BIN") || !strings.Contains(seat.Caveat, "peer-setup does not provision agy") {
		t.Fatalf("gemini = %+v, want the platform warning plus the version drift and its fix (the higher gate's fix only — the pinned agy build is not fetchable, so the drift itself adds no fix line), and caveat", seat)
	}
}

func TestCollectGeminiNewerAgyIsReadyWithHonorNotice(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Roster = []string{"gemini"}
	home, _ := d.Home()
	token := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	d.Stat = func(path string) (os.FileInfo, error) {
		if path == token {
			return fakeTokenInfo{}, nil
		}
		return nil, os.ErrNotExist
	}
	pin := gemini.CheckAgyVersionFor("", d.Platform).Pin
	newer := nextPatchVersion(t, pin)
	d.Probe = func(_ context.Context, p string, args ...string) (string, error) {
		switch filepath.Base(p) + " " + strings.Join(args, " ") {
		case "agy --version":
			return "agy v" + newer + "\r\n", nil
		case "agy models":
			return gemini.DefaultModel + "\n", nil
		default:
			return "", os.ErrNotExist
		}
	}
	report := Collect(context.Background(), d)
	seat := report.Seats[0]
	_, date, platform := gemini.MeasurementFor(d.Platform)
	wantWarning := "installed agy " + newer + " is newer than measured agy " + pin + "; fence limits count as not enforced until this version is measured (measured " + date + " on " + platform + ") (unmeasured)"
	if !report.Ready || seat.Status != "ready" || !seat.ClaimsUnmeasured || seat.Source != "PATH" || seat.HonorReason != "unmeasured" || seat.Warning != wantWarning {
		t.Fatalf("newer agy must remain ready with a disclosed honor downgrade: report=%+v seat=%+v", report, seat)
	}
	if strings.Contains(seat.Caveat, "peer-setup does not provision agy") {
		t.Fatalf("newer installed agy is not a provisioning failure: %+v", seat)
	}
}

func TestCollectGeminiVersionDriftUsesConfiguredPlatformPin(t *testing.T) {
	platform := "linux"
	if runtime.GOOS == "linux" {
		platform = "darwin"
	}
	real := checkAgyVersionFor
	t.Cleanup(func() { checkAgyVersionFor = real })
	checkAgyVersionFor = func(installed, checked string) gemini.AgyVersionDrift {
		drift := real(installed, checked)
		drift.Drifted = checked == platform
		return drift
	}

	d, _ := fixtureDeps(t)
	d.Roster = []string{"gemini"}
	d.Platform = platform
	home, _ := d.Home()
	token := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	d.Stat = func(path string) (os.FileInfo, error) {
		if path == token {
			return fakeTokenInfo{}, nil
		}
		return nil, os.ErrNotExist
	}
	pinned := gemini.CheckAgyVersionFor("", platform).Pin
	d.Probe = func(_ context.Context, p string, args ...string) (string, error) {
		switch filepath.Base(p) + " " + strings.Join(args, " ") {
		case "agy --version":
			return "agy " + pinned, nil
		case "agy models":
			return gemini.DefaultModel + "\n", nil
		default:
			return "", os.ErrNotExist
		}
	}

	seat := Collect(context.Background(), d).Seats[0]
	if !seat.ClaimsUnmeasured {
		t.Fatalf("doctor did not check agy %s against %s, the platform it inspects: %+v", pinned, platform, seat)
	}
}

func nextPatchVersion(t *testing.T, version string) string {
	t.Helper()
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		t.Fatalf("measurement pin %q is not major.minor.patch", version)
	}
	patch, err := strconv.Atoi(parts[2])
	if err != nil {
		t.Fatalf("measurement pin %q has an invalid patch: %v", version, err)
	}
	return parts[0] + "." + parts[1] + "." + strconv.Itoa(patch+1)
}

type fakeTokenInfo struct{ os.FileInfo }

func (fakeTokenInfo) Mode() os.FileMode { return 0600 }
func (fakeTokenInfo) Size() int64       { return 42 }

func TestCollectUniformDriftBlockAllFourSeats(t *testing.T) {
	d, paths := fixtureDeps(t)
	root, _ := d.Home()
	copilotBin := filepath.Join(root, "copilot")
	securityBin := filepath.Join(root, "security")
	for _, p := range []string{copilotBin, securityBin} {
		if err := os.WriteFile(p, []byte("OFFLINE FAKE NOT EXECUTABLE CODE"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	paths["copilot"] = copilotBin
	paths["security"] = securityBin
	d.Platform = "darwin"

	token := filepath.Join(root, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(token), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("TOKEN_FIXTURE_NEVER_READ_BY_COLLECTOR"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(token)
	d.Stat = func(path string) (os.FileInfo, error) {
		if path == token {
			return fi, nil
		}
		return nil, os.ErrNotExist
	}
	copilotHome := filepath.Join(root, ".copilot")
	if err := os.MkdirAll(copilotHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copilotHome, "config.json"), []byte(`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"login":"octo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	d.Probe = func(_ context.Context, p string, args ...string) (string, error) {
		switch filepath.Base(p) + " " + strings.Join(args, " ") {
		case "codex --version":
			return "codex-cli 0.154.0", nil
		case "codex login status":
			return "Logged in using ChatGPT", nil
		case "agy --version":
			return "agy 1.2.0", nil
		case "agy models":
			return gemini.DefaultModel + "\tGemini default\n", nil
		case "claude --version":
			return "2.1.1 (Claude Code)", nil
		case "claude auth status":
			return `{"loggedIn":true,"authMethod":"claude.ai"}`, nil
		case "copilot --version":
			return "GitHub Copilot CLI 1.0.122.", nil
		case "copilot --help --no-auto-update":
			return "Commands:\n  status  Show signed-in account\n\n", nil
		case "copilot status --no-auto-update":
			return "Signed in as octo", nil
		default:
			t.Fatalf("unexpected probe %s %v", p, args)
			return "", nil
		}
	}

	r := Collect(context.Background(), d)
	if !r.Ready || len(r.Seats) != 4 {
		t.Fatalf("report = %+v", r)
	}
	codexPin, codexDate, codexPlat := codex.Measurement()
	geminiPin, geminiDate, geminiPlat := gemini.MeasurementFor("darwin")
	claudePin, claudeDate, claudePlat := claude.Measurement()
	copilotPin, copilotDate, copilotPlat := copilot.Measurement()

	want := map[string]string{
		"codex":   "installed codex-cli 0.154.0 is older than measured codex-cli " + codexPin + "; fence claims stand unchanged (measured " + codexDate + " on " + codexPlat + ")",
		"gemini":  "installed agy 1.2.0 is older than measured agy " + geminiPin + "; fence limits count as not enforced until this version is measured (measured " + geminiDate + " on " + geminiPlat + ") (unmeasured)",
		"claude":  "installed claude CLI 2.1.1 is older than measured claude CLI " + claudePin + "; fence claims stand unchanged (measured " + claudeDate + " on " + claudePlat + ")",
		"copilot": "installed copilot 1.0.122 is newer than measured copilot " + copilotPin + "; fence limits count as not enforced until this version is measured (measured " + copilotDate + " on " + copilotPlat + ")",
	}
	for _, s := range r.Seats {
		got := s.Note
		if s.Seat == "gemini" {
			got = s.Warning
		}
		if !s.ClaimsUnmeasured || got != want[s.Seat] {
			t.Fatalf("%s drift = %q (claims_unmeasured=%v), want %q", s.Seat, got, s.ClaimsUnmeasured, want[s.Seat])
		}
	}
}

func TestGeminiModelParts(t *testing.T) {
	for _, tc := range []struct {
		model, family, effort string
	}{
		{"gemini-4-helium-medium", "helium-medium", "medium"},
		{"gemini-helium-medium", "helium-medium", "medium"},
		{"gemini-4.5-neon-xhigh", "neon-xhigh", "xhigh"},
		{"gemini-helium", "", ""},
		{"gemini-4-helium", "", ""},
		{"gemini-4", "", ""},
		{"claude-opus-5-5-high", "", ""},
		{"gemini-helium-", "", ""},
		{"gemini-4-helium-", "", ""},
		{"gemini--medium", "", ""},
		{"gemini-4--medium", "", ""},
		{"gemini-pro-orchestrator", "", ""},
		{"gemini-pro-orchestrator-neon", "", ""},
	} {
		family, effort := geminiModelParts(tc.model)
		if family != tc.family || effort != tc.effort {
			t.Errorf("geminiModelParts(%q) = %q, %q; want %q, %q", tc.model, family, effort, tc.family, tc.effort)
		}
	}
}
