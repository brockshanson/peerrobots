package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/mcpinstall"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

// PlanVersion is the plan artifact's own schema version
// (schemas/setup-plan.v1.json). It is independent of the peer release
// version: a plan written by one peer-setup must be readable by the next
// one that shares this number, and refused by one that does not.
const PlanVersion = "1.0.0"

// Effect is what a step does to the machine. It is structurally distinct
// from the step's KIND for the same reason the bridge contract separates
// intent from effect: a host, a sandbox, or a reviewer applies policy to
// the effect, and a kind they have never heard of must still carry an
// effect they understand.
type Effect string

const (
	// EffectCreate writes something that does not exist yet.
	EffectCreate Effect = "create"
	// EffectModify changes something that does. Modify always implies a
	// prior state worth retaining, which is what makes Reversible
	// meaningful.
	EffectModify Effect = "modify"
	// EffectNone is a step that confirms rather than changes — present in
	// a plan so the receipt can report it, not so apply can act on it.
	EffectNone Effect = "none"
)

// Step is one unit of a plan. A step is written by plan and executed
// verbatim by apply; nothing downstream recomputes what a step should do.
type Step struct {
	// ID is stable for a given (kind, host) pair so two plans of the same
	// shape diff cleanly.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Host is the host id this step targets, empty for host-neutral steps.
	Host       string     `json:"host,omitempty"`
	Capability Capability `json:"capability"`
	// Summary is one line an operator reads in the preview.
	Summary string `json:"summary"`
	Effect  Effect `json:"effect"`
	// Targets are the paths this step writes, as far as they are known at
	// plan time. A step whose targets cannot be known until apply says so
	// in Summary rather than listing a guess.
	Targets []string `json:"targets,omitempty"`
	// Reversible states whether apply can undo this step. False is not a
	// refusal — it is a disclosure, and the spec requires it be marked
	// explicitly in the preview rather than discovered at rollback time.
	Reversible bool `json:"reversible"`
	// Manual marks a step peer-setup will NOT perform: editing a shell
	// profile, installing a Go toolchain, running `make install` from a
	// clean tag checkout. Automation may never depend on these being
	// silently handled (the spec's "Mark reversible and manual actions
	// explicitly").
	Manual bool `json:"manual"`
	// Because records why this step is in the plan — usually the detected
	// state that made it necessary. A plan a human is asked to approve
	// should not require them to re-derive the reasoning.
	Because string `json:"because,omitempty"`
}

// Creator identifies the tool that wrote a plan, so apply can refuse an
// artifact from a build it cannot honor.
type Creator struct {
	Tool    string `json:"tool"`
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	// Dirty is carried rather than hidden: a plan written by an unstamped
	// development build is legitimate for local work and must never be
	// mistaken for one a release produced.
	Dirty bool `json:"dirty"`
}

// Plan is the frozen artifact. Terraform's guarantee is the one being
// borrowed and it is worth stating exactly: `plan` computes this, `apply`
// executes THIS, and apply never recomputes a step from the detection
// embedded here. The Digest is what makes that checkable rather than
// merely intended.
type Plan struct {
	SetupPlanVersion string  `json:"setup_plan_version"`
	CreatedBy        Creator `json:"created_by"`
	CreatedAt        string  `json:"created_at"`

	// Preset is what was selected. Recommended is what detection would
	// have chosen, with its reason. Keeping both means a plan that
	// overrode the recommendation records that it did.
	Preset            Preset       `json:"preset"`
	Recommended       Preset       `json:"recommended"`
	RecommendedReason string       `json:"recommended_reason"`
	Capabilities      []Capability `json:"capabilities"`

	// Detection is the world as it was when this plan was computed. Apply
	// re-detects and compares: a plan is a description of a transition
	// FROM a specific state, and applying it to a different one is not
	// the operation the operator approved.
	Detection Detection `json:"detection"`

	Steps             []Step `json:"steps"`
	PeerCommand       string `json:"peer_command,omitempty"`
	PeerCommandSource string `json:"peer_command_source,omitempty"`

	// Digest is the sha256 of this artifact with the digest field itself
	// empty. It is the last field written and the first thing apply
	// checks.
	Digest string `json:"digest"`
}

// BuildPlan computes a plan for a preset against a detection pass. It
// performs no I/O beyond what mcpinstall's dry run already does and
// mutates nothing.
func BuildPlan(env Env, d Detection, p Preset) (Plan, error) {
	env = env.withDefaults()

	command, commandSource := resolvePeerCommand(env, d)
	rec, reason := Recommend(d)
	caps := CapabilitiesFor(p, d)

	pl := Plan{
		PeerCommand:       command,
		PeerCommandSource: commandSource,
		SetupPlanVersion:  PlanVersion,
		CreatedBy:         creator(),
		CreatedAt:         env.Now().UTC().Format(time.RFC3339),
		Preset:            p,
		Recommended:       rec,
		RecommendedReason: reason,
		Capabilities:      caps,
		Detection:         d,
	}

	for _, c := range caps {
		steps, err := stepsForCapability(env, d, c)
		if c == CapMCP && (p == PresetClaude || p == PresetCodex || p == PresetAllHosts) {
			var bridges []Step
			for _, h := range d.Hosts {
				if (p == PresetAllHosts || h.ID == string(p)) && bridgeMCPInstallable(d, h.ID) {
					host := h.ID
					bridges = append(bridges, Step{ID: "mcp.bridge." + host, Kind: "mcp_bridge_confirm", Capability: CapMCP, Host: host, Effect: EffectNone, Reversible: true, Summary: "confirm peer MCP registration supplied by the " + host + " bridge", Because: "enabled host bridge supplies MCP registration"})
				}
			}
			if len(bridges) > 0 {
				steps = bridges
			}
		}
		if err != nil {
			return Plan{}, err
		}
		pl.Steps = append(pl.Steps, steps...)
	}
	for _, h := range d.Hosts {
		if h.State == StatePresent && filepath.IsAbs(h.CommandPath) {
			path, err := seatpaths.ConfigPath(env.Getenv, env.HomeDir)
			if err != nil {
				return Plan{}, err
			}
			pl.Steps = append(pl.Steps, seatPathsStep(env, path, seatpaths.KeepStored(path, detectedSeatPaths(d))))
			break
		}
	}
	pl.Steps = append(pl.Steps, savedVarsSteps(env, d)...)
	sort.SliceStable(pl.Steps, func(i, j int) bool { return pl.Steps[i].ID < pl.Steps[j].ID })

	if err := pl.Freeze(); err != nil {
		return Plan{}, err
	}
	return pl, nil
}

func creator() Creator {
	r := buildinfo.NewReport()
	c := Creator{Tool: "peer-setup", Dirty: buildinfo.DirtyBuild()}
	if raw, err := json.Marshal(r); err == nil {
		var m struct {
			Version string `json:"version"`
			Commit  string `json:"commit"`
		}
		if json.Unmarshal(raw, &m) == nil {
			c.Version = m.Version
			c.Commit = m.Commit
		}
	}
	return c
}

func stepsForCapability(env Env, d Detection, c Capability) ([]Step, error) {
	switch c {
	case CapRuntime:
		return []Step{runtimeStep(d)}, nil
	case CapMCP:
		return []Step{mcpStep(env, d)}, nil

	}

	if hostID := hostIDForBridgeCapability(c); hostID != "" {
		return bridgeSteps(d, hostID, c)
	}
	return nil, fmt.Errorf("setup: capability %q has no plan step; either implement one or remove it from the preset table", c)
}

func runtimeStep(d Detection) Step {
	s := Step{
		ID:         "runtime.peer",
		Kind:       "runtime",
		Capability: CapRuntime,
		Effect:     EffectNone,
		Reversible: true,
		Manual:     true,
	}
	switch {
	case d.Runtime.State == StatePresent && len(d.Runtime.Conflicts) > 0:
		s.Summary = fmt.Sprintf("resolve PATH shadowing: %s wins, but %d other peer binaries are on PATH behind it", d.Runtime.Path, len(d.Runtime.Conflicts))
		s.Targets = d.Runtime.Conflicts
		s.Because = "a shadowed peer is why an upgrade can appear to do nothing"
	case d.Runtime.State == StatePresent:
		s.Summary = fmt.Sprintf("peer %s is installed at %s; no action", d.Runtime.Version, d.Runtime.Path)
		s.Because = "detected present"
	default:
		s.Summary = "install peer from a clean checkout of a release tag (`make install`)"
		s.Because = fmt.Sprintf("peer detected %s", d.Runtime.State)
	}
	return s
}

func mcpStep(env Env, d Detection) Step {
	s := Step{
		ID:         "mcp.register",
		Kind:       "mcp_register",
		Capability: CapMCP,
		Reversible: true,
	}
	res, err := mcpinstall.Install(mcpinstall.Options{
		Getenv:      env.Getenv,
		HomeDir:     env.HomeDir,
		PeerCommand: func() string { c, _ := resolvePeerCommand(env, d); return c }(),
		DryRun:      true,
	})
	if err != nil {
		s.Effect = EffectNone
		s.Manual = true
		s.Summary = fmt.Sprintf("MCP registration could not be previewed: %v", err)
		s.Because = "mcpinstall dry run failed"
		return s
	}
	switch res.Outcome {
	case mcpinstall.OutcomeNoConfig:
		s.Effect = EffectNone
		s.Manual = true
		s.Summary = res.Message
		s.Because = "standalone registration is manual; a snippet is not installed MCP"
	case mcpinstall.OutcomeUnchanged:
		s.Effect = EffectNone
		s.Targets = []string{res.ConfigPath}
		s.Summary = fmt.Sprintf("MCP server %q already registered in %s; no change", res.ServerName, res.ConfigPath)
		s.Because = "detected present and matching"
	default:
		s.Effect = EffectModify
		s.Targets = []string{res.ConfigPath}
		s.Summary = fmt.Sprintf("register MCP server %q in %s", res.ServerName, res.ConfigPath)
		s.Because = "mcpinstall dry run reports the entry is absent or differs"
	}
	return s
}

func bridgeSteps(d Detection, hostID string, c Capability) ([]Step, error) {
	surface, ok := pluginpkg.Surfaces[hostID]
	if !ok {
		return nil, fmt.Errorf("setup: capability %q names host %q, which has no pluginpkg.Surfaces entry", c, hostID)
	}
	var host HostDetection
	for _, h := range d.Hosts {
		if h.ID == hostID {
			host = h
			break
		}
	}

	s := Step{
		ID:         "bridge." + hostID,
		Kind:       "plugin_install",
		Host:       hostID,
		Capability: c,
		Effect:     EffectCreate,
		Reversible: true,
		Targets:    []string{filepath.Join(host.ConfigDir, pluginsSubdir)},
	}

	if reason, hand := pluginpkg.HandMaintainedHosts[hostID]; hand {
		s.Kind = "plugin_tree_install"
		s.Summary = fmt.Sprintf("install the %s bridge from the checked-in marketplace tree", surface.Display)
		s.Because = reason
	} else {
		s.Summary = fmt.Sprintf("emit the %s plugin from plugin/payload and install it", surface.Display)
		s.Because = fmt.Sprintf("pluginpkg has a Layout for %q, so the plugin is generated rather than checked in", hostID)
	}

	if host.State != StatePresent {
		s.Effect = EffectNone
		s.Manual = true
		s.Summary = fmt.Sprintf("%s is %s on this machine; install the host CLI before its bridge", surface.Display, host.State)
		s.Because = fmt.Sprintf("host detected %s", host.State)
		return []Step{s}, nil
	}

	switch host.BridgeState {
	case StatePresent:
		s.Effect = EffectNone
		s.Summary = fmt.Sprintf("%s bridge already installed and matching contract %s; no change", surface.Display, host.Bridge.ContractVersion)
		s.Because = "capability document found, meets floor, contract version matched"
	case StateStale:
		s.Effect = EffectModify
		if host.Bridge != nil && host.Bridge.PayloadDrift {
			installed := shortDigest(host.Bridge.PayloadDigest)
			if installed == "" {
				installed = "none (installed before payload digests)"
			}
			s.Summary = fmt.Sprintf("replace the %s bridge: its installed payload (%s) is not the one this build ships (%s)", surface.Display, installed, shortDigest(host.Bridge.ExpectedPayloadDigest))
			s.Because = fmt.Sprintf("payload digest mismatch under matching contract %s", host.Bridge.ContractVersion)
			break
		}
		s.Summary = fmt.Sprintf("replace the %s bridge: installed contract %s, this tool builds %s", surface.Display, host.Bridge.ContractVersion, contractVersionOfThisBuild())
		s.Because = fmt.Sprintf("contract skew %s", host.Bridge.Skew)
	case StateUnhealthy:
		s.Effect = EffectModify
		s.Summary = fmt.Sprintf("replace the %s bridge: its capability document is below the contract floor", surface.Display)
		s.Because = "capability document does not meet the contract floor"
	case StateUnavailable:
		s.Effect = EffectModify
		s.Summary = fmt.Sprintf("replace the %s bridge: a capability document is present but unreadable or invalid", surface.Display)
		s.Because = "capability document found but could not be parsed or validated"
	case StateUnknown:
		s.Because = fmt.Sprintf("no confirmed plugin root for %q; installing establishes one", hostID)
	}

	if hostID == "claude" || hostID == "codex" {
		s.Summary += "; this bridge supplies peer MCP registration"
	}
	return []Step{s, bridgeRegisterStep(surface, hostID, c, host)}, nil
}

func bridgeRegisterStep(surface pluginpkg.Surface, hostID string, c Capability, host HostDetection) Step {
	s := Step{
		ID:         "bridge." + hostID + ".register",
		Kind:       "plugin_register",
		Host:       hostID,
		Capability: c,
		Effect:     EffectCreate,
		Reversible: false,
		Targets:    []string{host.ConfigDir},
		Summary:    fmt.Sprintf("register the bridge with %s through its own installer", surface.Display),
		Because:    "a bridge tree on disk is not an installed bridge; the host must be told about it",
	}

	inst, ok := pluginpkg.Installers[hostID]
	if !ok {
		s.Effect = EffectNone
		s.Manual = true
		s.Summary = fmt.Sprintf("%s has no known install command; the bridge is written to disk, and %s may not load it", surface.Display, surface.Display)
		s.Because = fmt.Sprintf("pluginpkg.Installers has no entry for %q, and guessing one would claim an install nobody has seen succeed", hostID)
		return s
	}

	s.Reversible = len(inst.Uninstall) > 0

	if host.State != StatePresent {
		s.Effect = EffectNone
		s.Manual = true
		s.Summary = fmt.Sprintf("%s is %s on this machine; its bridge cannot be registered", surface.Display, host.State)
		s.Because = fmt.Sprintf("host detected %s", host.State)
		return s
	}

	switch host.BridgeRegistration {
	case pluginpkg.RegistrationEnabled:
		if bridgeTreeWillBeReplaced(host) {
			s.Effect = EffectModify
			s.Summary = fmt.Sprintf("re-register %s with %s so the host replaces its cached copy of the bridge being replaced", inst.PluginID(), surface.Display)
			s.Because = fmt.Sprintf("%s is enabled from a copy of the old tree; uninstalling and reinstalling through its own installer is the measured way to refresh it", inst.PluginID())
			break
		}
		s.Effect = EffectNone
		s.Summary = fmt.Sprintf("%s already reports %s installed and enabled; no change", surface.Display, inst.PluginID())
		s.Because = fmt.Sprintf("`%s %s` lists it enabled", surface.Command, strings.Join(inst.List, " "))
	case pluginpkg.RegistrationDisabled:
		s.Effect = EffectModify
		s.Summary = fmt.Sprintf("%s reports %s installed but disabled; re-register it", surface.Display, inst.PluginID())
		s.Because = "a disabled plugin is registered and will not load, which is not the same as absent"
	case pluginpkg.RegistrationUnknown:
		s.Because = fmt.Sprintf("%s did not report what it has installed; registering is the only way to establish it", surface.Display)
	}
	return s
}

func bridgeTreeWillBeReplaced(host HostDetection) bool {
	switch host.BridgeState {
	case StateStale, StateUnhealthy, StateUnavailable:
		return true
	}
	return false
}

func (p Plan) canonicalBytes() ([]byte, error) {
	c := p
	c.Digest = ""
	return json.Marshal(c)
}

// Freeze computes and sets the plan's digest. It is called once, by
// BuildPlan, at the end.
func (p *Plan) Freeze() error {
	raw, err := p.canonicalBytes()
	if err != nil {
		return fmt.Errorf("setup: cannot canonicalize plan: %w", err)
	}
	p.Digest = hashutil.SHA256Hex(raw)
	return nil
}

// ErrPlanTampered is returned when a plan's digest does not match its
// content. Apply must refuse such an artifact rather than repair it: the
// entire value of the frozen-plan model is that what was reviewed is what
// runs.
var ErrPlanTampered = errors.New("setup: plan digest does not match plan content")

// ErrPlanVersion is returned when a plan artifact's schema version is not
// one this build understands.
var ErrPlanVersion = errors.New("setup: unsupported plan artifact version")

// VerifyDigest recomputes the digest and compares. It is exported because
// apply is a different verb in a different slice and must be able to check
// an artifact it did not write.
func (p Plan) VerifyDigest() error {
	if p.SetupPlanVersion != PlanVersion {
		return fmt.Errorf("%w: artifact is %q, this build understands %q", ErrPlanVersion, p.SetupPlanVersion, PlanVersion)
	}
	raw, err := p.canonicalBytes()
	if err != nil {
		return fmt.Errorf("setup: cannot canonicalize plan: %w", err)
	}
	if got := hashutil.SHA256Hex(raw); got != p.Digest {
		return fmt.Errorf("%w: recomputed %s, artifact claims %s", ErrPlanTampered, got, p.Digest)
	}
	return nil
}

// LoadPlan parses and verifies a plan artifact. Every caller that reads a
// plan from disk goes through here, so no path exists that trusts an
// artifact without checking its digest.
func LoadPlan(raw []byte) (Plan, error) {
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return Plan{}, fmt.Errorf("setup: plan artifact is not valid JSON: %w", err)
	}
	if err := p.VerifyDigest(); err != nil {
		return Plan{}, err
	}
	return p, nil
}

func contractVersionOfThisBuild() string { return bridge.ContractVersion }

var isolatingVars = []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"}

func detectedSeatPaths(d Detection) map[string]string {
	paths := map[string]string{}
	for _, h := range d.Hosts {
		if h.State == StatePresent && filepath.IsAbs(h.CommandPath) {
			paths[h.ID] = h.CommandPath
		}
	}
	return paths
}

func seatPathsRecorded(path string, want map[string]string) bool {
	raw, err := fsutil.ReadFile(path)
	if err != nil {
		return false
	}
	var got map[string]string
	if json.Unmarshal(raw, &got) != nil {
		return false
	}
	return maps.Equal(got, want)
}

func seatPathsStep(env Env, path string, want map[string]string) Step {
	s := Step{ID: "seats.paths", Kind: "seat_paths", Capability: CapRuntime, Summary: "record detected absolute agent executable paths for GUI-launched peer", Effect: EffectModify, Reversible: true, Targets: []string{path}, Because: "GUI clients may start peer with a minimal PATH"}
	unchanged := func(s Step) Step {
		if seatPathsRecorded(path, want) {
			s.Effect = EffectNone
			s.Summary = "seat-paths file already records the detected agent executables; no change"
			s.Because = "recorded paths match this detection"
		}
		return s
	}
	var set []string
	for _, v := range isolatingVars {
		if env.Getenv(v) != "" {
			set = append(set, v)
		}
	}
	if len(set) == 0 {
		return unchanged(s)
	}
	by := strings.Join(set, " and ")
	if env.IncludeHostWide {
		s.Summary = "host-wide: " + s.Summary + " (outside the profile " + by + " isolates; included by --include-host-wide)"
		s.Because += "; included although " + by + " isolates this run, because --include-host-wide was given"
		return unchanged(s)
	}
	s.Manual = true
	s.Summary = "skipped, host-wide: " + s.Summary + " (outside the profile " + by + " isolates); re-plan with --include-host-wide to write it"
	s.Because = by + " isolates this run and the seat-paths file is shared by every GUI-launched peer on the host"
	return s
}
