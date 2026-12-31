package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	copilotdriver "github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	geminidriver "github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/savedvars"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

const pluginsSubdir = "plugins"

const bridgeSearchMaxDepth = 6

// Env is the injected environment one detection pass runs against.
// Filesystem access deliberately is NOT injected: tests point HomeDir at a
// t.TempDir() and exercise the real os calls, so the walking, symlink, and
// permission behavior under test is the behavior that ships.
type Env struct {
	// CopilotLocate resolves the binary without executing it. Default detect
	// uses this path because Copilot's own CLI is outside peer's custody.
	CopilotLocate func(func(string) string, func(string) (string, error)) (string, string)
	// CopilotInspect runs only the measured --version probe used by --probe
	// and plan. It is separate from CopilotLocate so plain detect cannot
	// accidentally acquire a host-CLI side effect.
	CopilotInspect func(func(string) string, func(string) (string, error)) (string, string, string)
	// AgyInspect shares the driver resolver and bounded version probe. Tests
	// may inject a passive fixture without probing a host installation.
	AgyInspect func(func(string) string, func(string) (string, error)) (string, string, string)
	// Executable locates peer-setup so its installed peer sibling can be used by GUI clients.
	Executable func() (string, error)
	Getenv     func(string) string
	HomeDir    func() (string, error)
	LookPath   func(string) (string, error)
	// Run executes a detected command and returns its combined output. It
	// exists so tests can detect "a host CLI is present at version X"
	// without installing that host CLI.
	Run func(name string, args ...string) ([]byte, error)
	// GoFloor is the minimum Go version an install-from-source path
	// requires, normally read from go.mod by the caller.
	GoFloor string
	// Now stamps a plan artifact. Injected so a test can assert that two
	// identical plans hash identically — a frozen-plan guarantee whose
	// digest moved with the clock would freeze nothing.
	Now   func() time.Time
	Saved savedvars.Registry
	// IncludeHostWide keeps host-wide steps (seats.paths) in a plan whose
	// run is isolated by CLAUDE_CONFIG_DIR or CODEX_HOME.
	IncludeHostWide bool

	// OS is the platform detection should report. It defaults to runtime.GOOS.
	// It also selects Claude Desktop's measured-path gate, so tests can exercise
	// an unmeasured platform without pretending the runner is that platform.
	// Host executable behavior continues to follow runtime.GOOS.
	OS string

	// Probe additionally runs each installed host CLI's own version and
	// plugin-list commands. Those commands belong to the host, not to
	// peer, and may write their own state (for example a config cache or
	// telemetry) and reach the network, so Detect leaves them off by
	// default and reports "not probed" instead of guessing.
	Probe bool

	payloadDigest func(host string) (string, error)
}

// DefaultEnv is the real environment.
func DefaultEnv() Env {
	return Env{
		Executable: os.Executable,
		Getenv:     os.Getenv,
		HomeDir:    os.UserHomeDir,
		LookPath:   exec.LookPath,
		OS:         runtime.GOOS,
		Run: func(name string, args ...string) ([]byte, error) {
			cmd := winshim.CommandContext(context.Background(), name, args...)
			cmd.Dir = envallow.ProbeDir(cmd.Path)
			return cmd.CombinedOutput()
		},
		Now:   time.Now,
		Saved: savedvars.System,
	}
}

func (e Env) withDefaults() Env {
	d := DefaultEnv()
	if e.Executable == nil {
		e.Executable = d.Executable
	}
	if e.AgyInspect == nil {
		e.AgyInspect = geminidriver.DetectAgyForSetup
	}
	if e.CopilotLocate == nil {
		e.CopilotLocate = copilotdriver.LocateCopilotForSetup
	}
	if e.CopilotInspect == nil {
		e.CopilotInspect = copilotdriver.DetectCopilotForSetup
	}
	if e.Getenv == nil {
		e.Getenv = d.Getenv
	}
	if e.HomeDir == nil {
		e.HomeDir = d.HomeDir
	}
	if e.LookPath == nil {
		e.LookPath = d.LookPath
	}
	if e.Run == nil {
		e.Run = d.Run
	}
	if e.Now == nil {
		e.Now = d.Now
	}
	if e.OS == "" {
		e.OS = d.OS
	}
	return e
}

// Platform is the machine peer-setup is running on.
type Platform struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
	// Shell is $SHELL, which drives which completion and PATH guidance a
	// plan emits. Empty when unset — common in CI and in a hook's
	// environment, and reported as empty rather than defaulted to a shell
	// the operator may not use.
	Shell string `json:"shell,omitempty"`
	Home  string `json:"home"`
}

// Component is one non-host thing detection reports on: the peer runtime,
// a Go toolchain.
type Component struct {
	Name    string `json:"name"`
	State   State  `json:"state"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	// Conflicts lists additional resolutions of the same command name
	// found on PATH behind the first. A shadowed peer is the mechanism
	// behind "I upgraded and nothing changed", so it is reported as data
	// rather than folded into a note.
	Conflicts []string `json:"conflicts,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

// BridgeDetection is what was found of a peer bridge inside one host.
type BridgeDetection struct {
	// CapabilityDocPath is where the bridge's capability document was
	// found, relative to nothing — it is an absolute path, because an
	// operator needs to be able to open it.
	CapabilityDocPath string `json:"capability_doc_path"`
	ContractVersion   string `json:"contract_version,omitempty"`
	CapabilityVersion string `json:"capability_version,omitempty"`
	// MeetsFloor is bridge.CapabilityDoc.MeetsFloor: a consult tool plus
	// inline_result. A document below the floor is a FAILED install, not
	// a degraded one — the contract says so explicitly.
	MeetsFloor bool `json:"meets_floor"`
	// Skew compares the document's declared contract version against the
	// contract version this binary was built with.
	Skew Skew `json:"skew"`
	// PayloadDigest is the installed document's payload_digest, and
	// ExpectedPayloadDigest the one this build would install. PayloadDrift
	// is set when the contract matched but the two differ or the first is
	// missing; the bridge is then reported stale.
	PayloadDigest         string `json:"payload_digest,omitempty"`
	ExpectedPayloadDigest string `json:"expected_payload_digest,omitempty"`
	PayloadDrift          bool   `json:"payload_drift,omitempty"`
}

// Skew is a three-state comparison: "the runtime is too old to answer" is
// maximal skew, not an absence of information, and must never share an
// outcome with "matched".
type Skew string

const (
	SkewMatched      Skew = "matched"
	SkewBridgeNewer  Skew = "bridge-newer"
	SkewBridgeOlder  Skew = "bridge-older"
	SkewUndetermined Skew = "undetermined"
)

// HostDetection is one host surface as found on this machine.
type HostDetection struct {
	ID      string `json:"id"`
	Display string `json:"display"`
	// State is the host CLI's own condition. Never StateUnauthorized or
	// StateUnhealthy — those require a functional probe, which detection
	// does not perform.
	State       State  `json:"state"`
	CommandPath string `json:"command_path,omitempty"`
	Version     string `json:"version,omitempty"`
	// ConfigDirEnv is the variable that relocates this host's config, or
	// empty when the host has none. Isolable is that fact stated as the
	// property a caller actually reasons about.
	ConfigDirEnv    string `json:"config_dir_env,omitempty"`
	Isolable        bool   `json:"isolable"`
	ConfigDir       string `json:"config_dir"`
	ConfigDirExists bool   `json:"config_dir_exists"`
	// SandboxMode is codex's windows sandbox mode as its config records it
	// ("unelevated", "elevated"), empty elsewhere. It decides what the
	// codex fence can claim on windows.
	SandboxMode string `json:"sandbox_mode,omitempty"`
	// BridgeRegistration is what the HOST'S OWN INSTALLER says about the
	// bridge, which is a different question from BridgeState.
	//
	// BridgeState answers "is there a valid bridge tree on disk under
	// this host's config directory". BridgeRegistration answers "will
	// this host load it". Those two disagreed on every machine peer-setup
	// had ever run on: apply wrote a complete tree, detection found its
	// capability document, verify reported the bridge present, and both
	// hosts reported zero plugins. Reporting only the first would report a
	// bare cached tree as a working install.
	//
	// pluginpkg.RegistrationUnknown covers both "this host has no
	// measured installer" (agy) and "we asked and could not tell", and is
	// never readable as "fine".
	BridgeRegistration pluginpkg.Registration `json:"bridge_registration"`

	// HandMaintained mirrors pluginpkg.HandMaintainedHosts: this host's
	// plugin tree is not emitted by pluginpkg.Emit, so a plan installs it
	// by a different route.
	HandMaintained string `json:"hand_maintained,omitempty"`
	// Bridge is nil when no capability document was found. BridgeState
	// carries the reason so nil is never ambiguous.
	Bridge      *BridgeDetection `json:"bridge,omitempty"`
	BridgeState State            `json:"bridge_state"`
	Notes       []string         `json:"notes,omitempty"`
}

// HostIsolationWarning is the receipt and plan disclosure for a host whose
// configuration cannot be moved out of the operator's live home directory.
// It is host-generic: the measured limitation currently applies to agy, but
// callers must not encode that fact as an agy-only special case.
func HostIsolationWarning(h HostDetection) string {
	if h.Isolable {
		return ""
	}
	name := h.Display
	if name == "" {
		name = h.ID
	}
	return fmt.Sprintf("WARNING: %s has no configuration-directory override; an apply cannot be isolated from the operator's live $HOME configuration", name)
}

// ClaudeDesktopExtensionDetection is Claude Desktop's own record of the
// peer extension. State is its registration state, not merely whether an
// old bundle directory happens to remain on disk.
type ClaudeDesktopExtensionDetection struct {
	State     State  `json:"state"`
	Version   string `json:"version,omitempty"`
	IsEnabled *bool  `json:"is_enabled"`
}

// ClaudeDesktopDetection is the read-only Desktop portion of setup
// detection. It deliberately sits outside Hosts: Claude Desktop is not a
// pluginpkg surface, so treating it as one would make the planner invent an
// apply route that this package does not own.
type ClaudeDesktopDetection struct {
	State     State                           `json:"state"`
	Extension ClaudeDesktopExtensionDetection `json:"extension"`
	Notes     []string                        `json:"notes,omitempty"`
}

// Detection is one complete preflight pass — the arrival ceremony's step 1.
// It is embedded verbatim into a plan artifact so apply can refuse a plan
// whose world has moved.
type Detection struct {
	Platform      Platform                `json:"platform"`
	Runtime       Component               `json:"runtime"`
	GoToolchain   Component               `json:"go_toolchain"`
	Hosts         []HostDetection         `json:"hosts"`
	ClaudeDesktop *ClaudeDesktopDetection `json:"claude_desktop,omitempty"`
}

// Detect runs a full preflight pass. It never mutates anything, never
// authenticates, and never runs a provider call: every command it executes
// is a version query against a binary the operator already installed.
func Detect(env Env) (Detection, error) {
	env = env.withDefaults()

	home, err := env.HomeDir()
	if err != nil {
		return Detection{}, fmt.Errorf("setup: cannot resolve home directory: %w", err)
	}

	d := Detection{
		Platform: Platform{
			OS:    env.OS,
			Arch:  runtime.GOARCH,
			Shell: env.Getenv("SHELL"),
			Home:  home,
		},
		Runtime:       detectRuntime(env),
		GoToolchain:   detectGoToolchain(env),
		ClaudeDesktop: detectClaudeDesktop(home, env.OS),
	}

	ids := make([]string, 0, len(pluginpkg.Surfaces))
	for id := range pluginpkg.Surfaces {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		d.Hosts = append(d.Hosts, detectHost(env, home, pluginpkg.Surfaces[id]))
	}
	return d, nil
}

func detectRuntime(env Env) Component {
	c := Component{Name: "peer", State: StateAbsent}

	path, err := env.LookPath("peer")
	if err != nil {
		c.Notes = append(c.Notes, "peer is not resolvable on PATH; an installed bridge that shells out to `peer` will not work until it is")
		return c
	}
	c.Path = path
	c.State = StatePresent
	c.Conflicts = shadowedResolutions(env, "peer", path)

	out, err := env.Run(path, "version", "--json")
	if err != nil {
		c.State = StateUnavailable
		c.Notes = append(c.Notes, fmt.Sprintf("`peer version --json` failed: %v", err))
		return c
	}
	var report struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
		Dirty   bool   `json:"dirty"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		c.State = StateUnavailable
		c.Notes = append(c.Notes, "`peer version --json` did not return JSON; this peer predates the machine-readable version report")
		return c
	}
	c.Version = report.Version
	if report.Dirty {
		c.Notes = append(c.Notes, "the installed peer was built from a tree with uncommitted changes; install a release build instead")
	}
	return c
}

func detectGoToolchain(env Env) Component {
	c := Component{Name: "go", State: StateAbsent}
	path, err := env.LookPath("go")
	if err != nil {
		c.Notes = append(c.Notes, "no Go toolchain on PATH; installing from source is unavailable and a prebuilt binary path is required")
		return c
	}
	c.Path = path
	c.State = StatePresent

	out, err := env.Run(path, "env", "GOVERSION")
	if err != nil {
		c.State = StateUnavailable
		c.Notes = append(c.Notes, fmt.Sprintf("`go env GOVERSION` failed: %v", err))
		return c
	}
	c.Version = strings.TrimPrefix(strings.TrimSpace(string(out)), "go")
	if env.GoFloor != "" && c.Version != "" && compareGoVersions(c.Version, env.GoFloor) < 0 {
		c.State = StateStale
		c.Notes = append(c.Notes, fmt.Sprintf("go %s is below the %s floor go.mod requires", c.Version, env.GoFloor))
	}
	return c
}

func detectHost(env Env, home string, s pluginpkg.Surface) HostDetection {
	h := HostDetection{
		ID:             s.ID,
		Display:        s.Display,
		State:          StateAbsent,
		ConfigDirEnv:   s.ConfigDirEnv,
		Isolable:       s.ConfigDirEnv != "",
		HandMaintained: pluginpkg.HandMaintainedHosts[s.ID],
		BridgeState:    StateUnknown,

		BridgeRegistration: pluginpkg.RegistrationUnknown,
	}
	if !h.Isolable {
		h.Notes = append(h.Notes, "this host has no configuration-directory override; $HOME is its only isolation, so it cannot be rehearsed in place on a machine in use")
	}

	h.ConfigDir = filepath.Join(home, s.ConfigDirRel)
	if v := env.Getenv(s.ConfigDirEnv); s.ConfigDirEnv != "" && v != "" {
		h.ConfigDir = v
		h.Notes = append(h.Notes, fmt.Sprintf("%s is set; this is not the default location", s.ConfigDirEnv))
	}
	if info, err := os.Stat(h.ConfigDir); err == nil && info.IsDir() {
		h.ConfigDirExists = true
	}

	var note string
	if s.ID == "copilot" {
		if env.Probe {
			h.CommandPath, h.Version, note = env.CopilotInspect(env.Getenv, env.LookPath)
		} else {
			h.CommandPath, note = env.CopilotLocate(env.Getenv, env.LookPath)
			if h.CommandPath != "" {
				h.Version = "not probed"
			}
		}
		if h.CommandPath != "" {
			h.State = StatePresent
		}
		if note != "" {
			h.Notes = append(h.Notes, note)
		}
	} else if s.ID == "agy" {
		path, version, note := env.AgyInspect(env.Getenv, env.LookPath)
		h.CommandPath, h.Version = path, version
		if path != "" {
			h.State = StatePresent
			if version == "" {
				h.State = StateUnavailable
			}
		} else if env.Getenv("PEER_AGY_BIN") != "" {
			h.State = StateUnavailable
		}
		if note != "" {
			h.Notes = append(h.Notes, note)
		}
	} else if path, err := env.LookPath(s.Command); err == nil {
		h.CommandPath = path
		h.State = StatePresent
		if !env.Probe {
			h.Version = "not probed"
			h.Notes = append(h.Notes, fmt.Sprintf("version not probed; pass --probe to run `%s %s`", s.Command, strings.Join(s.VersionArgs, " ")))
		} else if out, err := env.Run(path, s.VersionArgs...); err == nil {
			h.Version = firstLine(string(out))
		} else {
			h.State = StateUnavailable
			h.Notes = append(h.Notes, fmt.Sprintf("`%s %s` failed: %v", s.Command, strings.Join(s.VersionArgs, " "), err))
		}
	} else {
		h.Notes = append(h.Notes, fmt.Sprintf("%s is not on PATH", s.Command))
	}

	if s.ID == "codex" && runtime.GOOS == "windows" {
		h.SandboxMode = codexdriver.WindowsSandboxMode(h.ConfigDir)
		h.Notes = append(h.Notes, codexSandboxModeNote(h.SandboxMode))
	}

	h.BridgeRegistration = detectRegistration(env, s.ID, h.State, h.CommandPath, &h.Notes)
	var bridgeNote string
	h.Bridge, h.BridgeState, bridgeNote = detectHostBridge(h.ConfigDir, h.ConfigDirExists, s.ID, h.BridgeRegistration)
	if bridgeNote != "" {
		h.Notes = append(h.Notes, bridgeNote)
	}
	notePayloadDrift(env, &h)
	return h
}

const (
	claudeDesktopDirRel          = "Library/Application Support/Claude"
	claudeDesktopExtensionsDir   = "Claude Extensions"
	claudeDesktopSettingsDir     = "Claude Extensions Settings"
	claudeDesktopPeerExtensionID = "local.mcpb.peerrobots.peer"
)

func detectClaudeDesktop(home, osName string) *ClaudeDesktopDetection {
	d := &ClaudeDesktopDetection{
		State:     StateUnknown,
		Extension: ClaudeDesktopExtensionDetection{State: StateUnknown},
	}
	if osName != "darwin" {
		d.Notes = append(d.Notes, "Claude Desktop extension locations are measured only on darwin; this platform is unknown rather than guessed")
		return d
	}

	root := filepath.Join(home, claudeDesktopDirRel)
	info, err := os.Stat(root)
	if os.IsNotExist(err) {
		d.State = StateAbsent
		d.Extension.State = StateAbsent
		return d
	}
	if err != nil {
		d.State = StateUnavailable
		d.Extension.State = StateUnavailable
		d.Notes = append(d.Notes, fmt.Sprintf("cannot read Claude Desktop configuration at %s: %v", root, err))
		return d
	}
	if !info.IsDir() {
		d.State = StateUnavailable
		d.Extension.State = StateUnavailable
		d.Notes = append(d.Notes, fmt.Sprintf("Claude Desktop configuration path %s is not a directory", root))
		return d
	}
	d.State = StatePresent

	settingsPath := filepath.Join(root, claudeDesktopSettingsDir, claudeDesktopPeerExtensionID+".json")
	bundleDir := filepath.Join(root, claudeDesktopExtensionsDir, claudeDesktopPeerExtensionID)
	info, err = os.Stat(bundleDir)
	if os.IsNotExist(err) {
		d.Extension.State = StateAbsent
		if settingsInfo, settingsErr := os.Stat(settingsPath); settingsErr == nil && !settingsInfo.IsDir() {
			d.Notes = append(d.Notes, fmt.Sprintf("peer Desktop extension settings registration exists at %s, but its bundle is missing at %s; treated as absent", settingsPath, bundleDir))
		}
		return d
	}
	if err != nil {
		d.Extension.State = StateUnavailable
		d.Notes = append(d.Notes, fmt.Sprintf("cannot read peer Desktop extension at %s: %v", bundleDir, err))
		return d
	}
	if !info.IsDir() {
		d.Extension.State = StateUnavailable
		d.Notes = append(d.Notes, fmt.Sprintf("peer Desktop extension path %s is not a directory", bundleDir))
		return d
	}

	manifestPath := filepath.Join(bundleDir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if os.IsNotExist(err) {
		d.Extension.State = StateAbsent
		d.Notes = append(d.Notes, fmt.Sprintf("peer Desktop extension directory exists but has no manifest at %s; treated as absent", manifestPath))
		return d
	}
	if err != nil {
		d.Extension.State = StateUnavailable
		d.Notes = append(d.Notes, fmt.Sprintf("cannot read peer Desktop extension manifest at %s: %v", manifestPath, err))
		return d
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		d.Extension.State = StateUnavailable
		d.Notes = append(d.Notes, fmt.Sprintf("peer Desktop extension manifest at %s is not readable JSON: %v", manifestPath, err))
		return d
	}
	d.Extension.Version = manifest.Version
	manifestHasVersion := manifest.Version != ""
	if !manifestHasVersion {
		d.Notes = append(d.Notes, fmt.Sprintf("peer Desktop extension manifest at %s has no version", manifestPath))
	}

	raw, err = os.ReadFile(settingsPath)
	if os.IsNotExist(err) {
		d.Extension.State = StateAbsent
		d.Notes = append(d.Notes, fmt.Sprintf("peer Desktop extension manifest is present, but Desktop has no matching settings registration at %s; this is an inferred registration mark, so treated as absent", settingsPath))
	} else if err != nil {
		d.Extension.State = StateUnavailable
		d.Notes = append(d.Notes, fmt.Sprintf("cannot read peer Desktop extension settings at %s: %v", settingsPath, err))
		return d
	} else {
		var settings struct {
			IsEnabled *bool `json:"isEnabled"`
		}
		if err := json.Unmarshal(raw, &settings); err != nil {
			d.Extension.State = StateUnavailable
			d.Notes = append(d.Notes, fmt.Sprintf("peer Desktop extension settings at %s are not readable JSON: %v", settingsPath, err))
			return d
		}
		d.Extension.IsEnabled = settings.IsEnabled
		if settings.IsEnabled == nil {
			d.Notes = append(d.Notes, fmt.Sprintf("peer Desktop extension settings at %s omit isEnabled; registration is unknown", settingsPath))
			d.Extension.State = StateUnknown
		} else {
			d.Extension.State = StatePresent
		}
	}
	if !manifestHasVersion {
		d.Extension.State = StateUnavailable
	}
	return d
}

func detectRegistration(env Env, hostID string, hostState State, commandPath string, notes *[]string) pluginpkg.Registration {
	inst, ok := pluginpkg.Installers[hostID]
	if !ok {
		*notes = append(*notes, fmt.Sprintf("%s has no measured install verb, so whether it would load a bridge cannot be determined here", hostID))
		return pluginpkg.RegistrationUnknown
	}
	if hostState != StatePresent || commandPath == "" {
		return pluginpkg.RegistrationUnknown
	}
	if !env.Probe {
		*notes = append(*notes, fmt.Sprintf("plugin registration not probed; pass --probe to run `%s %s`", hostID, strings.Join(inst.List, " ")))
		return pluginpkg.RegistrationUnknown
	}
	out, err := env.Run(commandPath, inst.List...)
	if err != nil {
		*notes = append(*notes, fmt.Sprintf("`%s %s` failed: %v", hostID, strings.Join(inst.List, " "), err))
		return pluginpkg.RegistrationUnknown
	}
	reg, err := pluginpkg.ParseInstalled(inst.ListFormat, out, inst.PluginID())
	if err != nil {
		*notes = append(*notes, err.Error())
		return pluginpkg.RegistrationUnknown
	}
	return reg
}

func detectHostBridge(configDir string, configDirExists bool, hostID string, reg pluginpkg.Registration) (*BridgeDetection, State, string) {
	if !configDirExists {
		return nil, StateAbsent, ""
	}
	root := filepath.Join(configDir, pluginsSubdir)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		if hostID == "agy" {
			return nil, StateUnknown, ""
		}
		return nil, StateAbsent, ""
	}

	docs, unreadable := findCapabilityDocs(root)
	var note string
	if len(unreadable) > 0 {
		note = fmt.Sprintf("could not tell whether %d plugin cache dir(s) are orphaned (%s); they were not counted as a bridge", len(unreadable), strings.Join(unreadable, ", "))
	}
	ownTree := filepath.Join(root, BridgePluginName) + string(filepath.Separator)
	var own, cache []string
	for _, d := range docs {
		if strings.HasPrefix(d, ownTree) {
			own = append(own, d)
		} else {
			cache = append(cache, d)
		}
	}
	var candidates []string
	switch reg {
	case pluginpkg.RegistrationEnabled:
		candidates = cache
		if len(candidates) == 0 {
			candidates = own
		}
	case pluginpkg.RegistrationAbsent, pluginpkg.RegistrationDisabled:
		candidates = own
		if len(cache) > 0 {
			note = joinNote(note, fmt.Sprintf("%s reports the plugin %s; %d host cache cop(ies) ignored as a bridge: %s", hostID, reg, len(cache), strings.Join(cache, ", ")))
		}
	default:
		candidates = append(append([]string{}, own...), cache...)
	}
	if len(candidates) == 0 {
		return nil, StateAbsent, note
	}
	found, ambiguous := pickCapabilityDoc(candidates)
	if ambiguous {
		note = joinNote(note, fmt.Sprintf("ambiguous bridge: %d copies with different payloads (%s); remove the stale one with the host's own uninstall verb", len(candidates), strings.Join(candidates, ", ")))
		return &BridgeDetection{CapabilityDocPath: found, Skew: SkewUndetermined}, StateUnknown, note
	}

	b := &BridgeDetection{CapabilityDocPath: found, Skew: SkewUndetermined}
	raw, err := fsutil.ReadFile(found)
	if err != nil {
		return b, StateUnavailable, note
	}
	var doc bridge.CapabilityDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return b, StateUnavailable, note
	}
	b.ContractVersion = doc.BridgeContractVersion
	b.CapabilityVersion = doc.BridgeCapabilityVersion
	b.PayloadDigest = doc.PayloadDigest
	if err := doc.Validate(); err != nil {
		return b, StateUnavailable, note
	}
	b.MeetsFloor = doc.MeetsFloor()
	b.Skew = compareContract(doc.BridgeContractVersion)

	switch {
	case !b.MeetsFloor:
		return b, StateUnhealthy, note
	case b.Skew == SkewMatched:
		return b, StatePresent, note
	case b.Skew == SkewUndetermined:
		return b, StateUnknown, note
	default:
		return b, StateStale, note
	}
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

func pickCapabilityDoc(candidates []string) (string, bool) {
	first := readPayloadDigest(candidates[0])
	for _, c := range candidates[1:] {
		if d := readPayloadDigest(c); d != first || d == "" {
			return candidates[0], true
		}
	}
	return candidates[0], false
}

func findCapabilityDoc(root string) string {
	docs, _ := findCapabilityDocs(root)
	if len(docs) == 0 {
		return ""
	}
	return docs[0]
}

func findCapabilityDocs(root string) ([]string, []string) {
	want := filepath.FromSlash(bridge.CapabilityDocumentPath)
	var found, unreadable []string
	_ = filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			if e != nil && e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr == nil && e.IsDir() && depth(rel) > bridgeSearchMaxDepth {
			return fs.SkipDir
		}
		if e.IsDir() {
			orphaned, oerr := isOrphanedCache(path)
			if oerr != nil {
				unreadable = append(unreadable, path)
				return fs.SkipDir
			}
			if orphaned {
				return fs.SkipDir
			}
		}
		if !e.IsDir() && strings.HasSuffix(path, want) {
			found = append(found, path)
		}
		return nil
	})
	return found, unreadable
}

const orphanedCacheMarker = ".orphaned_at"

func isOrphanedCache(dir string) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, orphanedCacheMarker))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

func depth(rel string) int {
	if rel == "." {
		return 0
	}
	return len(strings.Split(rel, string(filepath.Separator)))
}

func compareContract(declared string) Skew {
	cmp, ok := compareSemver(declared, bridge.ContractVersion)
	if !ok {
		return SkewUndetermined
	}
	switch {
	case cmp == 0:
		return SkewMatched
	case cmp > 0:
		return SkewBridgeNewer
	default:
		return SkewBridgeOlder
	}
}

func shadowedResolutions(env Env, name, first string) []string {
	var out []string
	seen := map[string]bool{first: true}
	for _, dir := range filepath.SplitList(env.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, name)
		info, err := os.Stat(cand)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		if seen[cand] {
			continue
		}
		seen[cand] = true
		out = append(out, cand)
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

func codexSandboxModeNote(mode string) string {
	switch mode {
	case "unelevated":
		return "codex's Windows sandbox is not elevated: writes are limited, net and services are not enforced"
	case "elevated":
		return "codex's windows sandbox is elevated: peer has not measured this mode, so no codex sandbox limit counts as enforced"
	case "":
		return "codex has no [windows] sandbox mode in its config yet; run codex once to choose one. Until then no codex sandbox limit counts as enforced"
	default:
		return fmt.Sprintf("codex's windows sandbox mode is %q, which peer does not know; no codex sandbox limit counts as enforced", mode)
	}
}
