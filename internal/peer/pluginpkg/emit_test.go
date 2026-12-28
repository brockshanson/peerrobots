package pluginpkg

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

func repoPayloadDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(wd, "..", "..", "..")
	dir := filepath.Join(root, "plugin", "payload")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("plugin/payload not found at %s: %v", dir, err)
	}
	return dir
}

func TestEmitClaudeProducesExpectedLayout(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	if _, err := Emit(payload, "claude", out); err != nil {
		t.Fatalf("Emit: %v", err)
	}

	for _, rel := range []string{
		filepath.Join(".claude-plugin", "plugin.json"),
		".mcp.json",
		filepath.Join("hooks", "hooks.json"),
	} {
		if _, err := os.Stat(filepath.Join(out, rel)); err != nil {
			t.Errorf("expected %s to exist: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "rules", "AGENTS.md")); err == nil {
		t.Error("claude layout must not receive rules/AGENTS.md (no rules slot)")
	}
	for _, cmd := range []string{"ask.md", "hire.md", "status.md"} {
		if _, err := os.Stat(filepath.Join(out, "commands", cmd)); err != nil {
			t.Errorf("expected commands/%s to exist: %v", cmd, err)
		}
	}
}

func TestEmitHookCommandSubstitutesPluginRoot(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()
	if _, err := Emit(payload, "claude", out, WithGOOS("linux")); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(out, "hooks", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), PlaceholderPluginRoot) {
		t.Error("emitted hooks.json still contains the unsubstituted placeholder")
	}
	if !strings.Contains(string(data), "${CLAUDE_PLUGIN_ROOT}") {
		t.Error("emitted hooks.json missing the claude plugin-root substitution")
	}
}

func TestEmitBridgeVersionMatchesRuntimeConstant(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()
	if _, err := Emit(payload, "claude", out); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(out, "bridge-version.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		BridgeContractVersion string `json:"bridge_contract_version"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.BridgeContractVersion != bridge.ContractVersion {
		t.Errorf("bridge-version.json declares %q, runtime constant is %q — the whole point of generating this file is that these can never drift apart", doc.BridgeContractVersion, bridge.ContractVersion)
	}
}

func TestEmitUnknownHostErrors(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()
	_, err := Emit(payload, "does-not-exist", out)
	if err == nil {
		t.Fatal("expected an error for an unknown host")
	}
}

func registerSyntheticDecl(t *testing.T, key, hostID string) {
	t.Helper()
	CapabilityDecls[key] = CapabilityDecl{
		HostID:       hostID,
		Display:      hostID,
		Capabilities: bridge.Capabilities{InlineResult: true, MCP: true},
		Tools: []bridge.Tool{
			{Name: "peer_ask", Intent: bridge.IntentConsult, Effect: bridge.EffectEngage},
		},
	}
	t.Cleanup(func() { delete(CapabilityDecls, key) })
}

func TestSecondHostIsADataChange(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	synthetic := Layout{
		ID:              "synthetic-host",
		ManifestPath:    "plugin.json",
		MCPConfigPath:   "mcp_config.json",
		HooksConfigPath: "hooks.json",
		RulesPath:       "rules/AGENTS.md",
		PluginRootVar:   "${SYNTHETIC_PLUGIN_ROOT}",
		HookEvents:      map[string]string{"SessionStart": "OnSessionOpen"},
	}
	Layouts["synthetic-host-test"] = synthetic
	defer delete(Layouts, "synthetic-host-test")
	registerSyntheticDecl(t, "synthetic-host-test", "synthetic-host")

	if _, err := Emit(payload, "synthetic-host-test", out); err != nil {
		t.Fatalf("Emit for a second, purely-data-driven host: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "plugin.json")); err != nil {
		t.Errorf("synthetic host manifest not at its declared path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "mcp_config.json")); err != nil {
		t.Errorf("synthetic host mcp config not at its declared path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "hooks.json")); err != nil {
		t.Errorf("synthetic host hooks not at its declared path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "rules", "AGENTS.md")); err != nil {
		t.Errorf("synthetic host rules not emitted: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(out, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "${SYNTHETIC_PLUGIN_ROOT}") {
		t.Error("synthetic host's own PluginRootVar was not substituted")
	}
	if !strings.Contains(string(data), "OnSessionOpen") {
		t.Error("hook was not translated into the synthetic host's event vocabulary")
	}
	if strings.Contains(string(data), "SessionStart") {
		t.Error("payload's canonical event name leaked into the emitted plugin — this is the sample0143 defect: it validates, installs, and never fires")
	}
}

func TestUndeclaredHookEventIsRefused(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	Layouts["forgetful-host-test"] = Layout{
		ID:              "forgetful-host",
		ManifestPath:    "plugin.json",
		MCPConfigPath:   "mcp_config.json",
		HooksConfigPath: "hooks.json",
		PluginRootVar:   "${FORGETFUL_PLUGIN_ROOT}",
		HookEvents:      map[string]string{},
	}
	defer delete(Layouts, "forgetful-host-test")
	registerSyntheticDecl(t, "forgetful-host-test", "forgetful-host")

	_, err := Emit(payload, "forgetful-host-test", out)
	if !errors.Is(err, ErrUndeclaredHookEvent) {
		t.Fatalf("expected ErrUndeclaredHookEvent for a host that declares no event vocabulary, got %v", err)
	}
	if !strings.Contains(err.Error(), "SessionStart") {
		t.Errorf("refusal must name the offending event so it is actionable, got: %v", err)
	}
}

func TestDeliberatelyOmittedHookIsReportedNotWritten(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	Layouts["no-session-event-host-test"] = Layout{
		ID:              "no-session-event-host",
		ManifestPath:    "plugin.json",
		MCPConfigPath:   "mcp_config.json",
		HooksConfigPath: "hooks.json",
		PluginRootVar:   "${NSE_PLUGIN_ROOT}",
		HookEvents:      map[string]string{"SessionStart": ""},
	}
	defer delete(Layouts, "no-session-event-host-test")
	registerSyntheticDecl(t, "no-session-event-host-test", "no-session-event-host")

	omitted, err := Emit(payload, "no-session-event-host-test", out)
	if err != nil {
		t.Fatalf("a host with no equivalent event must still emit a plugin: %v", err)
	}
	if len(omitted) != 1 || omitted[0].Event != "SessionStart" {
		t.Fatalf("the omission must be REPORTED to the caller, got %+v", omitted)
	}
	if !strings.Contains(omitted[0].String(), "no equivalent lifecycle event") {
		t.Errorf("omission message must say why, got %q", omitted[0].String())
	}
	if _, err := os.Stat(filepath.Join(out, "hooks.json")); !os.IsNotExist(err) {
		t.Errorf("expected no hooks file when every hook was omitted, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "plugin.json")); err != nil {
		t.Errorf("manifest missing: %v", err)
	}
}

func TestValidatePayloadRejectsParentDirectoryReference(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "manifest.json"), `{"name":"x","version":"1.0.0","description":"d","author":{"name":"a"}}`)
	mustWriteFile(t, filepath.Join(dir, "mcp-servers.json"), `{"mcpServers":{}}`)
	mustWriteFile(t, filepath.Join(dir, "hooks.json"), `{"hooks":{}}`)
	mustWriteFile(t, filepath.Join(dir, "commands", "evil.md"), "---\n---\nSee ../../etc/passwd for details.\n")

	_, err := Emit(dir, "claude", t.TempDir())
	if err == nil {
		t.Fatal("expected a parent-directory-reference rejection")
	}
	if !strings.Contains(err.Error(), "parent-directory reference") {
		t.Errorf("error does not name the parent-directory-reference rule: %v", err)
	}
}

func TestValidateAllowsIncidentalDoubleDot(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "manifest.json"), `{"name":"x","version":"1.0.0","description":"Retry..and succeed.","author":{"name":"a"}}`)
	mustWriteFile(t, filepath.Join(dir, "mcp-servers.json"), `{"mcpServers":{}}`)
	mustWriteFile(t, filepath.Join(dir, "hooks.json"), `{"hooks":{}}`)

	if _, err := Emit(dir, "claude", t.TempDir()); err != nil {
		t.Fatalf("incidental \"..\" (not a path traversal) must not be rejected: %v", err)
	}
}

func TestEmitAgyProducesExpectedLayout(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	omitted, err := Emit(payload, "agy", out)
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}

	for _, rel := range []string{
		"plugin.json",
		"mcp_config.json",
		filepath.Join("rules", "AGENTS.md"),
	} {
		if _, err := os.Stat(filepath.Join(out, rel)); err != nil {
			t.Errorf("expected %s to exist: %v", rel, err)
		}
	}
	for _, cmd := range []string{"ask.md", "hire.md", "status.md"} {
		if _, err := os.Stat(filepath.Join(out, "commands", cmd)); err != nil {
			t.Errorf("expected commands/%s to exist: %v", cmd, err)
		}
	}

	if len(omitted) != 1 || omitted[0].Event != "SessionStart" || omitted[0].Host != "agy" {
		t.Fatalf("expected SessionStart reported omitted for host agy, got %+v", omitted)
	}
	if _, err := os.Stat(filepath.Join(out, "hooks.json")); !os.IsNotExist(err) {
		t.Errorf("agy layout must ship no hooks.json when its only hook was omitted, stat err = %v", err)
	}
}

func TestEmitAgyOutputHasNoClaudeShapedPaths(t *testing.T) {
	payload := repoPayloadDir(t)
	out := t.TempDir()

	if _, err := Emit(payload, "agy", out); err != nil {
		t.Fatalf("Emit: %v", err)
	}

	for _, claudeShaped := range []string{
		filepath.Join(".claude-plugin", "plugin.json"),
		".mcp.json",
		filepath.Join("hooks", "hooks.json"),
	} {
		if _, err := os.Stat(filepath.Join(out, claudeShaped)); err == nil {
			t.Errorf("agy output must not contain the claude-shaped path %s", claudeShaped)
		}
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEmitFromAModelessFSStillShipsAnExecutableHook(t *testing.T) {
	payload := readOnlyPayload(t)
	out := filepath.Join(t.TempDir(), "plugin")
	if _, err := EmitFS(payload, "claude", out); err != nil {
		t.Fatalf("EmitFS: %v", err)
	}

	script := filepath.Join(out, "scripts", "session-reconcile.sh")
	info, err := os.Stat(script)
	if err != nil {
		t.Fatalf("stat the emitted hook script: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("emitted %s with mode %o: the hook is not executable, so it installs and never fires", script, info.Mode().Perm())
	}

	manifest := filepath.Join(out, filepath.FromSlash(Layouts["claude"].ManifestPath))
	info, err = os.Stat(manifest)
	if err != nil {
		t.Fatalf("stat the emitted manifest: %v", err)
	}
	if info.Mode().Perm()&0o111 != 0 {
		t.Errorf("emitted %s executable (%o); only scripts/ is meant to run", manifest, info.Mode().Perm())
	}
}

func TestEmittedFileModeDecidesByPath(t *testing.T) {
	for _, c := range []struct {
		path string
		want os.FileMode
	}{
		{"scripts/session-reconcile.sh", 0o755},
		{"scripts/nested/deeper.sh", 0o755},
		{"commands/ask.md", 0o644},
		{".claude-plugin/plugin.json", 0o644},
		{"bridge-version.json", 0o644},
	} {
		if got := EmittedFileMode(c.path); got != c.want {
			t.Errorf("EmittedFileMode(%q) = %o, want %o", c.path, got, c.want)
		}
	}
}

func readOnlyPayload(t *testing.T) fs.FS {
	t.Helper()
	src := os.DirFS(repoPayloadDir(t))
	out := fstest.MapFS{}
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		out[p] = &fstest.MapFile{Data: data, Mode: 0o444}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
