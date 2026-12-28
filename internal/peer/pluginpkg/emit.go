package pluginpkg

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

// PlaceholderPluginRoot is the literal token the payload's hooks.json
// carries in place of a host-specific "my own directory" expression. Emit
// replaces every occurrence with the target Layout's PluginRootVar.
const PlaceholderPluginRoot = "{{PLUGIN_ROOT}}"

const (
	payloadManifestFile  = "manifest.json"
	payloadMCPFile       = "mcp-servers.json"
	payloadHooksFile     = "hooks.json"
	payloadCommandsDir   = "commands"
	payloadScriptsDir    = "scripts"
	payloadRulesFile     = "rules/AGENTS.md"
	emittedBridgeVersion = "bridge-version.json"
	emittedCommandsDir   = "commands"
	emittedScriptsDir    = "scripts"
)

// UnknownHostVersion is what an emitted capability document carries in
// host.version when nobody measured the host — `peer plugin emit` run on a
// build machine, for instance. It is a deliberate sentinel rather than an
// empty string or a plausible guess: host.version is host-authored,
// untrusted, and display-only by contract (§6), so "unknown" is the honest
// value and is never load-bearing for negotiation.
const UnknownHostVersion = "unknown"

const hostVersionMaxLen = 64

// EmitOption configures Emit. The variadic form exists so the caller that
// KNOWS a fact can supply it and the callers that do not stay unchanged.
type EmitOption func(*emitConfig)

type emitConfig struct {
	hostVersion string
	goos        string
}

// WithGOOS names the OS the emitted plugin will run on, for the per-OS hook
// form (see applyWindowsExec). Emit runs on the machine it installs for, so
// the default is runtime.GOOS; tests pass it to emit another OS's shape.
func WithGOOS(goos string) EmitOption {
	return func(c *emitConfig) {
		if goos = strings.TrimSpace(goos); goos != "" {
			c.goos = goos
		}
	}
}

// WithHostVersion supplies the host's own version string for the emitted
// capability document. peer-setup passes the version from the FROZEN plan's
// detection — apply executes a plan, it does not re-measure the world —
// while a bare `peer plugin emit` leaves it at UnknownHostVersion.
func WithHostVersion(v string) EmitOption {
	return func(c *emitConfig) {
		if v = strings.TrimSpace(v); v != "" {
			if len(v) > hostVersionMaxLen {
				v = v[:hostVersionMaxLen]
			}
			c.hostVersion = v
		}
	}
}

// Emit reads the host-neutral payload at payloadDir and writes a plugin for
// the named host into outDir, per that host's Layout. outDir is created if
// absent. Emit returns an error rather than a partial plugin on any
// failure, including a no-parent-directory-reference check ("cached plugin
// has no parent-directory references") run over everything it wrote.
//
// The returned []OmittedHook names every payload hook the target host has no
// lifecycle event for and that was therefore deliberately not written. It
// is not an error condition — but a caller that discards it silently
// re-creates the defect this mechanism closed, so callers are expected to
// surface it.
func Emit(payloadDir, host, outDir string, opts ...EmitOption) ([]OmittedHook, error) {
	return EmitFS(os.DirFS(payloadDir), host, outDir, opts...)
}

// EmitFS is Emit over an arbitrary payload filesystem. It exists because
// an installed peer-setup carries its payload inside the binary: the
// alternative — unpacking the embedded copy to a temp directory and
// calling the path API — buys nothing and costs a failure mode plus a
// receipt that names a directory the operator will never find, because it
// is deleted before they read it.
//
// The payload FS is rooted at the payload directory itself: os.DirFS(dir)
// for a checkout, peerrobots.PayloadFS() for the embedded copy. Nothing
// here reads a file mode off it — see EmittedFileMode.
func EmitFS(payload fs.FS, host, outDir string, opts ...EmitOption) ([]OmittedHook, error) {
	layout, ok := Layouts[host]
	if !ok {
		known := make([]string, 0, len(Layouts))
		for id := range Layouts {
			known = append(known, id)
		}
		return nil, fmt.Errorf("pluginpkg: unknown host %q (known: %v)", host, known)
	}
	decl, ok := CapabilityDecls[host]
	if !ok {
		return nil, fmt.Errorf("pluginpkg: host %q has a Layout but no CapabilityDecls entry; a plugin with no capability document cannot be detected by peer-setup (see capability.go)", host)
	}

	cfg := emitConfig{hostVersion: UnknownHostVersion, goos: runtime.GOOS}
	for _, o := range opts {
		o(&cfg)
	}

	if err := validatePayload(payload); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("pluginpkg: create output dir: %w", err)
	}

	if err := emitManifest(payload, outDir, layout); err != nil {
		return nil, err
	}
	if err := emitMCPConfig(payload, outDir, layout); err != nil {
		return nil, err
	}
	omitted, err := emitHooks(payload, outDir, layout, cfg.goos)
	if err != nil {
		return nil, err
	}
	if layout.RulesPath != "" {
		if err := copyFileFS(payload, payloadRulesFile, outDir, filepath.ToSlash(layout.RulesPath)); err != nil {
			return nil, fmt.Errorf("pluginpkg: emit rules: %w", err)
		}
	}
	if err := copyTreeFS(payload, payloadCommandsDir, outDir, emittedCommandsDir); err != nil {
		return nil, fmt.Errorf("pluginpkg: emit commands: %w", err)
	}
	if err := copyTreeFS(payload, payloadScriptsDir, outDir, emittedScriptsDir); err != nil {
		return nil, fmt.Errorf("pluginpkg: emit scripts: %w", err)
	}
	if err := emitBridgeVersion(outDir); err != nil {
		return nil, err
	}
	if err := emitCapabilityDoc(outDir, decl, cfg.hostVersion); err != nil {
		return nil, err
	}

	if err := validateEmittedNoParentRefs(outDir); err != nil {
		return nil, err
	}
	return omitted, nil
}

func emitManifest(payload fs.FS, outDir string, layout Layout) error {
	data, err := fs.ReadFile(payload, payloadManifestFile)
	if err != nil {
		return fmt.Errorf("pluginpkg: read manifest: %w", err)
	}
	var probe map[string]any
	if err := json.Unmarshal(data, &probe); err != nil {
		return fmt.Errorf("pluginpkg: manifest.json is not valid JSON: %w", err)
	}
	dst := filepath.Join(outDir, layout.ManifestPath)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("pluginpkg: create manifest dir: %w", err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("pluginpkg: write manifest: %w", err)
	}
	return nil
}

func emitMCPConfig(payload fs.FS, outDir string, layout Layout) error {
	data, err := fs.ReadFile(payload, payloadMCPFile)
	if err != nil {
		return fmt.Errorf("pluginpkg: read mcp config: %w", err)
	}
	var probe map[string]any
	if err := json.Unmarshal(data, &probe); err != nil {
		return fmt.Errorf("pluginpkg: mcp-servers.json is not valid JSON: %w", err)
	}
	dst := filepath.Join(outDir, layout.MCPConfigPath)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("pluginpkg: create mcp config dir: %w", err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("pluginpkg: write mcp config: %w", err)
	}
	return nil
}

// ErrUndeclaredHookEvent is returned when the payload declares a hook under
// an event name the target host's Layout says nothing about. It is a
// refusal, not a warning: the alternative — emitting the payload's event
// name verbatim — is what produced an agy plugin that validated, installed,
// and never fired.
var ErrUndeclaredHookEvent = errors.New("pluginpkg: payload hook event is undeclared for this host")

// OmittedHook records one hook the payload declares that the target host has
// no equivalent event for, and that Emit therefore deliberately did not
// write. The caller is expected to SURFACE these — an omission nobody is
// told about is the same silence this whole mechanism exists to end.
type OmittedHook struct {
	// Event is the payload's canonical event name, e.g. "SessionStart".
	Event string
	// Host is the layout ID the hook was dropped for.
	Host string
}

func (o OmittedHook) String() string {
	return fmt.Sprintf("hook %q not emitted: host %q has no equivalent lifecycle event", o.Event, o.Host)
}

func emitHooks(payload fs.FS, outDir string, layout Layout, goos string) ([]OmittedHook, error) {
	data, err := fs.ReadFile(payload, payloadHooksFile)
	if err != nil {
		return nil, fmt.Errorf("pluginpkg: read hooks: %w", err)
	}
	resolved := strings.ReplaceAll(string(data), PlaceholderPluginRoot, layout.PluginRootVar)

	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(resolved), &doc); err != nil {
		return nil, fmt.Errorf("pluginpkg: hooks.json is not valid JSON after substitution: %w", err)
	}
	rawHooks, ok := doc["hooks"]
	if !ok {
		return nil, fmt.Errorf("pluginpkg: hooks.json has no \"hooks\" object")
	}
	var byEvent map[string]json.RawMessage
	if err := json.Unmarshal(rawHooks, &byEvent); err != nil {
		return nil, fmt.Errorf("pluginpkg: hooks.json \"hooks\" is not an object keyed by event: %w", err)
	}

	translated := make(map[string]json.RawMessage, len(byEvent))
	var omitted []OmittedHook
	events := make([]string, 0, len(byEvent))
	for event := range byEvent {
		events = append(events, event)
	}
	sort.Strings(events)
	for _, event := range events {
		hostEvent, declared := layout.HookEvents[event]
		if !declared {
			return nil, fmt.Errorf("%w: payload hook event %q, host %q — add it to that Layout's HookEvents (map it to the host's event name, or to \"\" to drop it deliberately)",
				ErrUndeclaredHookEvent, event, layout.ID)
		}
		if hostEvent == "" {
			omitted = append(omitted, OmittedHook{Event: event, Host: layout.ID})
			continue
		}
		groups, err := applyWindowsExec(byEvent[event], layout.WindowsExecHooks && goos == "windows")
		if err != nil {
			return nil, fmt.Errorf("pluginpkg: hooks.json event %q: %w", event, err)
		}
		translated[hostEvent] = groups
	}

	if len(translated) == 0 {
		return omitted, nil
	}
	doc["hooks"], err = json.Marshal(translated)
	if err != nil {
		return nil, fmt.Errorf("pluginpkg: re-encode translated hooks: %w", err)
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("pluginpkg: encode hooks: %w", err)
	}
	dst := filepath.Join(outDir, layout.HooksConfigPath)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, fmt.Errorf("pluginpkg: create hooks dir: %w", err)
	}
	if err := os.WriteFile(dst, append(out, '\n'), 0o644); err != nil {
		return nil, fmt.Errorf("pluginpkg: write hooks: %w", err)
	}
	return omitted, nil
}

const payloadWindowsExecKey = "windowsExec"

func applyWindowsExec(raw json.RawMessage, useExec bool) (json.RawMessage, error) {
	if !strings.Contains(string(raw), `"`+payloadWindowsExecKey+`"`) {
		return raw, nil
	}
	var groups []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &groups); err != nil {
		return nil, fmt.Errorf("hook groups are not an array of objects: %w", err)
	}
	for _, group := range groups {
		rawHooks, ok := group["hooks"]
		if !ok {
			continue
		}
		var hooks []map[string]json.RawMessage
		if err := json.Unmarshal(rawHooks, &hooks); err != nil {
			return nil, fmt.Errorf("a group's \"hooks\" is not an array of objects: %w", err)
		}
		for _, hook := range hooks {
			execRaw, ok := hook[payloadWindowsExecKey]
			if !ok {
				continue
			}
			delete(hook, payloadWindowsExecKey)
			if !useExec {
				continue
			}
			var exec struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			}
			if err := json.Unmarshal(execRaw, &exec); err != nil || exec.Command == "" || exec.Args == nil {
				return nil, fmt.Errorf("%q must be {\"command\": <executable>, \"args\": [...]}", payloadWindowsExecKey)
			}
			cmd, _ := json.Marshal(exec.Command)
			args, _ := json.Marshal(exec.Args)
			hook["command"], hook["args"] = cmd, args
		}
		encoded, err := json.Marshal(hooks)
		if err != nil {
			return nil, err
		}
		group["hooks"] = encoded
	}
	return json.Marshal(groups)
}

func emitBridgeVersion(outDir string) error {
	doc := struct {
		BridgeContractVersion string `json:"bridge_contract_version"`
	}{BridgeContractVersion: bridge.ContractVersion}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("pluginpkg: marshal bridge-version.json: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(outDir, emittedBridgeVersion), data, 0o644); err != nil {
		return fmt.Errorf("pluginpkg: write bridge-version.json: %w", err)
	}
	return nil
}

func emitCapabilityDoc(outDir string, decl CapabilityDecl, hostVersion string) error {
	doc := bridge.CapabilityDoc{
		BridgeCapabilityVersion: bridge.CapabilityDocVersion,
		BridgeContractVersion:   bridge.ContractVersion,
		Host: bridge.Host{
			ID:      decl.HostID,
			Version: hostVersion,
			Display: decl.Display,
		},
		Capabilities: decl.Capabilities,
		Tools:        decl.Tools,
	}
	if err := doc.Validate(); err != nil {
		return fmt.Errorf("pluginpkg: capability declaration for host %q is invalid: %w", decl.HostID, err)
	}
	if !doc.MeetsFloor() {
		return fmt.Errorf("pluginpkg: capability declaration for host %q is below the contract floor (consult tool plus inline_result, bridge-contract.md §4); peer-setup would treat this install as failed", decl.HostID)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("pluginpkg: marshal capability document: %w", err)
	}
	data = append(data, '\n')
	dst := filepath.Join(outDir, filepath.FromSlash(bridge.CapabilityDocumentPath))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("pluginpkg: create capability document dir: %w", err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("pluginpkg: write capability document: %w", err)
	}
	return nil
}

// EmittedFileMode is the mode one emitted plugin file gets, decided by
// its path inside the plugin rather than by the mode of whatever it was
// copied from. relPath is slash-separated and relative to the plugin root.
//
// This is the fix for go:embed's silent mode loss: every file read out of
// an embed.FS reports 0444, so a source-mode-preserving copy would emit
// scripts/session-reconcile.sh (the payload's one shipped hook script)
// non-executable — a SessionStart hook that exists, validates, installs,
// and never fires. Deciding the mode by path instead makes the two sources
// produce identical trees: a plugin emitted from a checkout and one
// emitted from the binary differ in no byte and no bit.
//
// scripts/ is the payload's hook directory by construction (see
// payloadScriptsDir); everything under it is meant to be run.
func EmittedFileMode(relPath string) fs.FileMode {
	for _, elem := range strings.Split(path.Clean(relPath), "/") {
		if elem == emittedScriptsDir {
			return 0o755
		}
	}
	return 0o644
}

func copyFileFS(payload fs.FS, srcPath, outDir, destRel string) error {
	data, err := fs.ReadFile(payload, srcPath)
	if err != nil {
		return err
	}
	dst := filepath.Join(outDir, filepath.FromSlash(destRel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	// Removed first, not truncated in place: an existing file may already
	// carry a mode OpenFile would keep, and this function's whole point is
	// that the emitted mode is decided here and nowhere else.
	if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(dst, data, EmittedFileMode(destRel))
}

func copyTreeFS(payload fs.FS, srcDir, outDir, destRel string) error {
	if _, err := fs.Stat(payload, srcDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return fs.WalkDir(payload, srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		target := path.Join(destRel, filepath.ToSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(outDir, filepath.FromSlash(target)), 0o755)
		}
		return copyFileFS(payload, p, outDir, target)
	})
}
