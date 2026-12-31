package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/mcpinstall"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

// ApplyOptions configures one apply run.
type ApplyOptions struct {
	peerCommand   string
	payloadSource *TreeSource
	codexSource   *TreeSource
	// PayloadDir is the host-neutral plugin payload (plugin/payload in a
	// source checkout) that pluginpkg reads. Empty means "resolve it" —
	// checkout first, then the copy embedded in this binary; see
	// ResolvePayloadSource. A NON-EMPTY value that does not resolve is an
	// error, not a fall-through to the embedded copy.
	PayloadDir string

	// CodexTreeDir is the checked-in Codex marketplace tree
	// (integrations/codex in a source checkout), resolved the same way.
	CodexTreeDir string

	// AllowDrift applies a plan even though the machine no longer matches
	// the detection the plan was frozen against. Off by default: a plan
	// describes a transition FROM a specific state, and applying it to a
	// different one is not the operation the operator approved.
	AllowDrift bool

	Prior *Receipt
}

// ErrPlanDrift is returned when the machine has moved since the plan was
// frozen and AllowDrift is not set.
var ErrPlanDrift = errors.New("setup: machine no longer matches the detection this plan was frozen against")

// ErrApplyFailed is returned when one or more steps failed. The receipt is
// still returned and still written by the caller: a failed apply that left
// no record is the worst of both outcomes.
var ErrApplyFailed = errors.New("setup: one or more steps failed")

// Apply executes a frozen plan.
//
// The Terraform guarantee this borrows is worth restating as code
// discipline rather than intent: every decision about WHAT to do was made
// at plan time and is read out of pl.Steps. Apply re-detects only to
// compare (drift), never to choose. If you find yourself wanting to call
// BuildPlan or stepsForCapability from here, the plan is not frozen.
func Apply(env Env, pl Plan, opts ApplyOptions) (Receipt, error) {
	env = env.withDefaults()
	env.Probe = true

	if err := pl.VerifyDigest(); err != nil {
		return Receipt{}, err
	}

	opts.peerCommand = pl.PeerCommand
	r := newReceipt(env, "apply", &pl)

	if err := preflightBridgeMCP(env, pl, &opts); err != nil {
		r.Entries = append(r.Entries, Entry{Capability: CapMCP, State: StateUnavailable, Outcome: OutcomeFailed, Provenance: Provenance{Method: MethodNotVerified, At: env.Now().UTC().Format("2006-01-02T15:04:05Z"), Detail: "bridge MCP source preflight"}, Message: err.Error()})
		_ = r.Freeze()
		return r, fmt.Errorf("%w: %v", ErrApplyFailed, err)
	}

	denv := env
	denv.payloadDigest = func(host string) (string, error) {
		return sourcePayloadDigest(host,
			func() (TreeSource, error) { return resolvedPayload(env, opts) },
			func() (TreeSource, error) { return resolvedCodex(env, opts) })
	}
	observed, err := Detect(denv)
	if err != nil {
		return Receipt{}, fmt.Errorf("setup: apply: re-detect: %w", err)
	}
	r.Drift = DriftBetween(pl.Detection, observed)
	if len(r.Drift) > 0 && !opts.AllowDrift {
		_ = r.Freeze()
		return r, fmt.Errorf("%w (%d difference(s); re-run plan, or pass --allow-drift to apply anyway)", ErrPlanDrift, len(r.Drift))
	}

	j := &journal{}
	failed := false

	for _, s := range pl.Steps {
		e := s.applyOne(denv, opts, j, pl.Detection)
		r.Entries = append(r.Entries, e)
		if e.Outcome == OutcomeFailed {
			failed = true
			break
		}
	}

	if failed {
		restoreErr := j.rollback()
		for i := range r.Entries {
			if r.Entries[i].Outcome == OutcomeApplied {
				r.Entries[i].Outcome = OutcomeRolledBack
				r.Entries[i].Reversed = true
				for t := range r.Entries[i].Targets {
					r.Entries[i].Targets[t] = hashTarget(r.Entries[i].Targets[t].Path)
				}
			}
		}
		if restoreErr != nil {
			r.Entries = append(r.Entries, Entry{
				Capability: "",
				State:      StateUnknown,
				Outcome:    OutcomeFailed,
				Provenance: Provenance{Method: MethodNotVerified, Detail: "rollback", At: env.Now().UTC().Format("2006-01-02T15:04:05Z")},
				Message:    fmt.Sprintf("rollback incomplete: %v. Some targets above are changed and some are not; check each one", restoreErr),
			})
		}
	}

	j.cleanup()

	if err := r.Freeze(); err != nil {
		return r, err
	}
	if failed {
		return r, ErrApplyFailed
	}
	return r, nil
}

func (s Step) applyOne(env Env, opts ApplyOptions, j *journal, planned Detection) (e Entry) {
	now := env.Now().UTC().Format("2006-01-02T15:04:05Z")
	e = Entry{
		Capability: s.Capability,
		StepID:     s.ID,
		Host:       s.Host,
		Provenance: Provenance{At: now},
	}
	defer func() {
		if warning := nonIsolableHostWarning(planned, s.Host); warning != "" {
			e.Message = appendEntryMessage(e.Message, warning)
		}
	}()

	if s.Manual {
		e.Outcome = OutcomeSkippedManual
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = "step is marked manual; peer-setup does not perform it"
		e.Message = s.Summary
		return e
	}

	if s.Kind == "mcp_bridge_confirm" {
		d, err := Detect(env)
		if err != nil {
			e.State, e.Outcome, e.Provenance.Method = StateUnavailable, OutcomeFailed, MethodNotVerified
			e.Message = err.Error()
			return e
		}
		e = confirmBridgeMCP(env, d, s.Host, e)
		if e.State != StatePresent {
			e.Outcome = OutcomeFailed
			e.Message += "; tree changes will roll back; host registration is not journal-reversible"
		}
		return e
	}
	if s.Effect == EffectNone {
		e.Outcome = OutcomeUnchanged
		e.State = StatePresent
		e.Provenance.Method = MethodPresence
		e.Provenance.Detail = "plan recorded no change needed: " + s.Because
		if s.Kind == "plugin_register" {
			e.Message = "matched-existing registration; no-op: " + s.Summary
			return e
		}
		e.Message = s.Summary
		if s.Kind == "plugin_install" || s.Kind == "plugin_tree_install" {
			return recordExistingBridge(env, s, e, opts, planned)
		}
		for _, t := range s.Targets {
			e.Targets = append(e.Targets, hashTarget(t))
		}
		return e
	}

	switch s.Kind {
	case "seat_paths":
		return applySeatPaths(s, e, j, planned)
	case "mcp_register":
		return applyMCP(env, s, e, j, opts.peerCommand)
	case "plugin_install":
		return applyPluginEmit(env, s, e, j, opts, planned)
	case "plugin_tree_install":
		return applyPluginTree(env, s, e, j, opts, planned)
	case "plugin_register":
		return applyPluginRegister(env, s, e)
	default:
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("plan step kind %q is not executable by this build (peer-setup %s); re-plan with a matching build", s.Kind, creator().Version)
		return e
	}
}

func nonIsolableHostWarning(planned Detection, host string) string {
	for _, h := range planned.Hosts {
		if h.ID == host {
			return HostIsolationWarning(h)
		}
	}
	return ""
}

func appendEntryMessage(message, suffix string) string {
	if suffix == "" {
		return message
	}
	if message == "" {
		return suffix
	}
	return message + "; " + suffix
}

func applyMCP(env Env, s Step, e Entry, j *journal, peerCommand string) Entry {
	for _, t := range s.Targets {
		if err := j.backup(t); err != nil {
			e.Outcome = OutcomeFailed
			e.State = StateUnknown
			e.Provenance.Method = MethodNotVerified
			e.Message = fmt.Sprintf("cannot back up %s before modifying it: %v", t, err)
			return e
		}
	}

	res, err := mcpinstall.Install(mcpinstall.Options{
		Getenv:      env.Getenv,
		HomeDir:     env.HomeDir,
		PeerCommand: peerCommand,
	})
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("MCP registration failed: %v", err)
		return e
	}

	e.Provenance.Method = MethodChecksum
	switch res.Outcome {
	case mcpinstall.OutcomeWritten:
		e.Outcome = OutcomeApplied
		e.State = StatePresent
		e.Provenance.Detail = fmt.Sprintf("registered MCP server %q in %s", res.ServerName, res.ConfigPath)
	case mcpinstall.OutcomeUnchanged:
		e.Outcome = OutcomeUnchanged
		e.State = StatePresent
		e.Provenance.Detail = fmt.Sprintf("MCP server %q already registered and matching in %s", res.ServerName, res.ConfigPath)
	case mcpinstall.OutcomeNoConfig:
		e.Outcome = OutcomeUnavailable
		e.State = StateUnavailable
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = "MCP registration is manual on this host"
		e.Message = res.Message
		return e
	default:
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("mcpinstall returned unexpected outcome %q", res.Outcome)
		return e
	}
	if res.ConfigPath != "" {
		e.Targets = append(e.Targets, hashTarget(res.ConfigPath))
	}
	return e
}

func applyPluginEmit(env Env, s Step, e Entry, j *journal, opts ApplyOptions, planned Detection) Entry {
	payload, err := resolvedPayload(env, opts)
	if err != nil {
		e.Outcome = OutcomeUnavailable
		e.State = StateUnavailable
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = "plugin payload not resolvable"
		e.Message = err.Error()
		return e
	}

	outDir, err := bridgeInstallDir(env, s.Host)
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = err.Error()
		return e
	}

	if err := j.lockedBackup(outDir, LockBridgeOutput); err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("cannot back up %s before replacing it: %v", outDir, err)
		return e
	}

	before := hashTarget(outDir)
	kept, err := clearForBridge(env, s.Host, outDir, before, opts, planned)
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = err.Error()
		return e
	}

	omitted, err := writeEmittedBridge(payload, s.Host, outDir, opts, planned)
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = appendEntryMessage(err.Error(), kept)
		return e
	}
	after := hashTarget(outDir)
	e.Outcome = outcomeFor(before, after)
	e.State = StatePresent
	e.Provenance.Method = MethodChecksum
	if e.Outcome == OutcomeUnchanged {
		e.Provenance.Detail = fmt.Sprintf("the %s plugin at %s already matched what this build emits; nothing was changed", s.Host, outDir)
	} else {
		e.Provenance.Detail = fmt.Sprintf("emitted the %s plugin from %s into %s", s.Host, payload.Origin, outDir)
	}
	e.Targets = append(e.Targets, after)

	if len(omitted) > 0 {
		names := make([]string, 0, len(omitted))
		for _, o := range omitted {
			names = append(names, fmt.Sprintf("%v", o))
		}
		e.Message = fmt.Sprintf("%d plugin hooks left out; %s has no event for them: %s",
			len(omitted), s.Host, strings.Join(names, "; "))
	}
	e.Message = appendEntryMessage(e.Message, kept)
	return e
}

func writeEmittedBridge(payload TreeSource, host, outDir string, opts ApplyOptions, planned Detection) ([]pluginpkg.OmittedHook, error) {
	inst, hasInstaller := pluginpkg.Installers[host]
	marketplace := hasInstaller && inst.NeedsEmittedMarketplace
	pluginOut := outDir
	if marketplace {
		pluginOut = filepath.Join(outDir, filepath.FromSlash(inst.PluginDirRel))
	}

	omitted, err := pluginpkg.EmitFS(payload.FS, host, pluginOut, pluginpkg.WithHostVersion(plannedHostVersion(planned, host)))
	if err != nil {
		return nil, fmt.Errorf("emitting the %s plugin failed: %w", host, err)
	}
	digest, err := pluginpkg.EmitDigest(payload.FS, host)
	if err == nil {
		err = stampPayloadDigest(pluginOut, digest)
	}
	if err != nil {
		return nil, fmt.Errorf("stamping the %s plugin's payload digest failed: %w", host, err)
	}
	if marketplace {
		marketplaceRoot := filepath.Join(outDir, filepath.FromSlash(inst.MarketplaceRootRel))
		if err := pluginpkg.WriteClaudeMarketplaceFor(marketplaceRoot, pluginOut, inst.MarketplaceName, marketplaceOwner); err != nil {
			return nil, fmt.Errorf("writing the %s marketplace envelope failed: %w", host, err)
		}
	}
	mcpFile := filepath.Join(pluginOut, filepath.FromSlash(pluginpkg.Layouts[host].MCPConfigPath))
	if _, err := os.Stat(mcpFile); err == nil {
		if err := rewritePeerMCP(mcpFile, opts.peerCommand); err != nil {
			return nil, err
		}
	}
	return omitted, nil
}

func writeCheckedInBridge(src TreeSource, host, outDir string, opts ApplyOptions) error {
	if err := copyTreeFrom(src.FS, outDir); err != nil {
		return fmt.Errorf("installing the %s marketplace tree failed: %w", host, err)
	}
	inst, ok := pluginpkg.Installers[host]
	if !ok {
		return nil
	}
	pluginDir := filepath.Join(outDir, filepath.FromSlash(inst.MarketplaceRootRel), filepath.FromSlash(inst.PluginDirRel))
	digest, err := checkedInTreeDigest(src.FS, host)
	if err == nil {
		err = stampPayloadDigest(pluginDir, digest)
	}
	if err != nil {
		return fmt.Errorf("stamping the %s plugin's payload digest failed: %w", host, err)
	}
	mcpFile := filepath.Join(pluginDir, ".mcp.json")
	if _, err := os.Stat(mcpFile); err == nil {
		return rewritePeerMCP(mcpFile, opts.peerCommand)
	}
	return nil
}

func plannedHostVersion(planned Detection, hostID string) string {
	for _, h := range planned.Hosts {
		if h.ID == hostID {
			return h.Version
		}
	}
	return ""
}

func applyPluginTree(env Env, s Step, e Entry, j *journal, opts ApplyOptions, planned Detection) Entry {
	src, err := resolvedCodex(env, opts)
	if err != nil {
		e.Outcome = OutcomeUnavailable
		e.State = StateUnavailable
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = "checked-in marketplace tree not resolvable"
		e.Message = err.Error()
		return e
	}

	outDir, err := bridgeInstallDir(env, s.Host)
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = err.Error()
		return e
	}

	if err := j.lockedBackup(outDir, LockBridgeOutput); err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("cannot back up %s before replacing it: %v", outDir, err)
		return e
	}

	before := hashTarget(outDir)
	kept, err := clearForBridge(env, s.Host, outDir, before, opts, planned)
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = err.Error()
		return e
	}

	if err := writeCheckedInBridge(src, s.Host, outDir, opts); err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = appendEntryMessage(err.Error(), kept)
		return e
	}
	after := hashTarget(outDir)
	e.Outcome = outcomeFor(before, after)
	e.State = StatePresent
	e.Provenance.Method = MethodChecksum
	if e.Outcome == OutcomeUnchanged {
		e.Provenance.Detail = fmt.Sprintf("the %s marketplace tree at %s already matched the checked-in tree; nothing was changed", s.Host, outDir)
	} else {
		e.Provenance.Detail = fmt.Sprintf("copied the %s marketplace tree from %s into %s", s.Host, src.Origin, outDir)
	}
	e.Targets = append(e.Targets, after)
	e.Message = kept
	return e
}

func bridgeInstallDir(env Env, hostID string) (string, error) {
	env = env.withDefaults()
	surface, ok := pluginpkg.Surfaces[hostID]
	if !ok {
		return "", fmt.Errorf("setup: host %q has no pluginpkg.Surfaces entry", hostID)
	}
	home, err := env.HomeDir()
	if err != nil {
		return "", fmt.Errorf("setup: cannot resolve home directory: %w", err)
	}
	configDir := ""
	if surface.ConfigDirEnv != "" {
		configDir = env.Getenv(surface.ConfigDirEnv)
	}
	if configDir == "" {
		configDir = filepath.Join(home, surface.ConfigDirRel)
	}
	return filepath.Abs(filepath.Join(configDir, pluginsSubdir, BridgePluginName))
}

// BridgePluginName is the directory name peer's bridge occupies inside a
// host's plugins root.
const BridgePluginName = "peerrobots"

// DriftBetween compares the detection a plan was frozen against with what
// is here now.
//
// It compares the facts a plan's STEPS were derived from — runtime state,
// each host's state and bridge state — and deliberately not everything
// detection reports. A host CLI's patch version moving is not a reason to
// refuse a plan that installs a bridge; that host's bridge appearing
// underneath you is.
func DriftBetween(planned, observed Detection) []Drift {
	var out []Drift
	add := func(field, p, o string) {
		if p != o {
			out = append(out, Drift{Field: field, Planned: p, Observed: o})
		}
	}

	add("runtime.state", string(planned.Runtime.State), string(observed.Runtime.State))
	add("runtime.path", planned.Runtime.Path, observed.Runtime.Path)

	obs := make(map[string]HostDetection, len(observed.Hosts))
	for _, h := range observed.Hosts {
		obs[h.ID] = h
	}
	for _, p := range planned.Hosts {
		o, ok := obs[p.ID]
		if !ok {
			out = append(out, Drift{Field: "host." + p.ID, Planned: string(p.State), Observed: "no longer reported"})
			continue
		}
		add("host."+p.ID+".state", string(p.State), string(o.State))
		add("host."+p.ID+".command_path", p.CommandPath, o.CommandPath)
		add("host."+p.ID+".bridge_state", string(p.BridgeState), string(o.BridgeState))
	}
	return out
}

type journal struct {
	seatPath string
	locks    map[string]func()
	dir      string
	entries  []journalEntry
}

type journalEntry struct {
	target  string
	saved   string
	existed bool
}

func (j *journal) ensureDir() error {
	if j.dir != "" {
		return nil
	}
	d, err := os.MkdirTemp("", "peer-setup-rollback-")
	if err != nil {
		return err
	}
	j.dir = d
	return nil
}

// Different receipts can cover the same target. Keep its lock until compensation finishes.
func (j *journal) lockedBackup(target string, lock func(string) (func(), error)) error {
	if j.locks == nil {
		j.locks = make(map[string]func())
	}
	if j.locks[target] == nil {
		unlock, err := lock(target)
		if err != nil {
			return err
		}
		j.locks[target] = unlock
	}
	return j.backup(target)
}

func (j *journal) backup(target string) error {
	if err := j.ensureDir(); err != nil {
		return err
	}
	e := journalEntry{target: target}

	info, err := os.Stat(target)
	switch {
	case os.IsNotExist(err):
		j.entries = append(j.entries, e)
		return nil
	case err != nil:
		return err
	}

	e.existed = true
	e.saved = filepath.Join(j.dir, fmt.Sprintf("%03d", len(j.entries)))
	if info.IsDir() {
		if err := copyTree(target, e.saved); err != nil {
			return err
		}
	} else {
		if err := copyFile(target, e.saved); err != nil {
			return err
		}
	}
	j.entries = append(j.entries, e)
	return nil
}

func (j *journal) rollback() error {
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for i := len(j.entries) - 1; i >= 0; i-- {
		e := j.entries[i]
		if !e.existed {
			if err := os.RemoveAll(e.target); err != nil && !os.IsNotExist(err) {
				note(fmt.Errorf("remove %s: %w", e.target, err))
			}
			continue
		}
		if e.target == j.seatPath {
			raw, err := os.ReadFile(e.saved)
			if err == nil {
				err = writeOwnerOnly(e.target, "seat-paths", raw)
			}
			note(err)
			continue
		}
		if err := os.RemoveAll(e.target); err != nil && !os.IsNotExist(err) {
			note(fmt.Errorf("clear %s: %w", e.target, err))
			continue
		}
		info, err := os.Stat(e.saved)
		if err != nil {
			note(fmt.Errorf("staged copy for %s is gone: %w", e.target, err))
			continue
		}
		if info.IsDir() {
			note(copyTree(e.saved, e.target))
		} else {
			if err := os.MkdirAll(filepath.Dir(e.target), 0o755); err != nil {
				note(err)
				continue
			}
			note(copyFile(e.saved, e.target))
		}
	}
	return firstErr
}

func (j *journal) cleanup() {
	for _, unlock := range j.locks {
		unlock()
	}
	if j.dir != "" {
		os.RemoveAll(j.dir)
	}
}

func copyFile(src, dst string) error {
	in, err := fsutil.OpenShared(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("setup: refusing to copy symlink %s", p)
		}
		return copyFile(p, target)
	})
}

func copyTreeFrom(src fs.FS, dst string) error {
	return fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dst, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("setup: refusing to copy symlink %s", p)
		}
		data, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return fsutil.WriteFile(target, data, pluginpkg.EmittedFileMode(p))
	})
}

func outcomeFor(before, after Target) Outcome {
	if before.Missing || before.SHA256 == "" {
		return OutcomeApplied
	}
	if before.SHA256 == after.SHA256 {
		return OutcomeUnchanged
	}
	return OutcomeApplied
}

const marketplaceOwner = "PeerRobots"

func applyPluginRegister(env Env, s Step, e Entry) (result Entry) {
	env = env.withDefaults()

	inst, ok := pluginpkg.Installers[s.Host]
	if !ok {
		e.Outcome = OutcomeUnavailable
		e.State = StateUnavailable
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = fmt.Sprintf("no measured install verb for %q", s.Host)
		e.Message = fmt.Sprintf("the %s bridge is staged on disk; this tool has no measured way to ask %s to load it, so it is not installed", s.Host, s.Host)
		return e
	}

	surface, ok := pluginpkg.Surfaces[s.Host]
	if !ok {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("setup: host %q has no pluginpkg.Surfaces entry", s.Host)
		return e
	}

	commandPath, err := env.LookPath(surface.Command)
	if err != nil {
		e.Outcome = OutcomeUnavailable
		e.State = StateAbsent
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = fmt.Sprintf("%s is not on PATH", surface.Command)
		e.Message = fmt.Sprintf("install the %s CLI before registering its bridge", surface.Display)
		return e
	}

	bridgeDir, err := bridgeInstallDir(env, s.Host)
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = err.Error()
		return e
	}
	marketplaceRoot := filepath.Join(bridgeDir, filepath.FromSlash(inst.MarketplaceRootRel))

	refreshed := ""
	if out, err := env.Run(commandPath, inst.List...); err == nil {
		if reg, err := pluginpkg.ParseInstalled(inst.ListFormat, out, inst.PluginID()); err == nil && reg == pluginpkg.RegistrationEnabled {
			u := unregisterBridge(env, s.Host, true)
			if u.After != pluginpkg.RegistrationAbsent {
				e.Outcome = OutcomeFailed
				e.State = StateUnhealthy
				e.Provenance.Method = MethodFunctional
				e.Provenance.Detail = u.Detail
				e.Message = fmt.Sprintf("could not take down the existing %s registration to refresh the host's cached copy of the replaced bridge: %s", inst.PluginID(), u.Detail)
				return e
			}
			refreshed = u.Detail
			defer func() {
				if result.Outcome == OutcomeFailed && result.State != StateStale {
					result.Message = fmt.Sprintf("the old %s registration was removed (%s) and not restored; %s may have no peer bridge. Re-run apply, or run `%s %s` then `%s %s`. %s",
						inst.PluginID(), refreshed, surface.Display,
						surface.Command, strings.Join(inst.Args(inst.MarketplaceAdd, marketplaceRoot), " "),
						surface.Command, strings.Join(inst.Args(inst.Install, marketplaceRoot), " "),
						result.Message)
				}
			}()
		}
	}

	for _, step := range []struct {
		what string
		args []string
	}{
		{"marketplace add", inst.Args(inst.MarketplaceAdd, marketplaceRoot)},
		{"install", inst.Args(inst.Install, marketplaceRoot)},
	} {
		out, err := env.Run(commandPath, step.args...)
		if err != nil {
			e.Outcome = OutcomeFailed
			e.State = StateUnhealthy
			e.Provenance.Method = MethodFunctional
			e.Provenance.Detail = fmt.Sprintf("`%s %s` failed", surface.Command, strings.Join(step.args, " "))
			e.Message = fmt.Sprintf("%s %s failed: %v: %s", surface.Display, step.what, err, strings.TrimSpace(string(out)))
			return e
		}
	}

	out, err := env.Run(commandPath, inst.List...)
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = fmt.Sprintf("`%s %s` failed after registering", surface.Command, strings.Join(inst.List, " "))
		e.Message = fmt.Sprintf("registration commands succeeded but %s would not say what it has installed: %v", surface.Display, err)
		return e
	}
	reg, err := pluginpkg.ParseInstalled(inst.ListFormat, out, inst.PluginID())
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = "host plugin list could not be parsed"
		e.Message = err.Error()
		return e
	}

	e.Provenance.Method = MethodFunctional
	switch reg {
	case pluginpkg.RegistrationEnabled:
		if msg := loadedCopyMismatch(bridgeDir, inst); msg != "" {
			e.Outcome = OutcomeFailed
			e.State = StateStale
			e.Provenance.Detail = fmt.Sprintf("%s reports %s enabled, but from a stale copy", surface.Display, inst.PluginID())
			e.Message = msg
			return e
		}
		e.Outcome = OutcomeApplied
		e.State = StatePresent
		e.Provenance.Detail = fmt.Sprintf("%s reports %s installed and enabled", surface.Display, inst.PluginID())
		e.Message = "registration installer ran; host now reports enabled (host-owned configuration bytes are not inspected)"
		if refreshed != "" {
			e.Message += "; the previous registration was taken down first so the host re-copied the replaced bridge (" + refreshed + ")"
		}
	case pluginpkg.RegistrationDisabled:
		e.Outcome = OutcomeFailed
		e.State = StateUnhealthy
		e.Provenance.Detail = fmt.Sprintf("%s reports %s installed but disabled", surface.Display, inst.PluginID())
		e.Message = fmt.Sprintf("%s is registered with %s and will not load until it is enabled", inst.PluginID(), surface.Display)
	default:
		e.Outcome = OutcomeFailed
		e.State = StateAbsent
		e.Provenance.Detail = fmt.Sprintf("%s does not report %s installed", surface.Display, inst.PluginID())
		e.Message = fmt.Sprintf("the install commands succeeded but %s still does not list %s, so it will not load the plugin", surface.Display, inst.PluginID())
	}
	return e
}

func loadedCopyMismatch(bridgeDir string, inst pluginpkg.HostInstaller) string {
	treeDoc := filepath.Join(bridgeDir, filepath.FromSlash(inst.MarketplaceRootRel), filepath.FromSlash(inst.PluginDirRel), filepath.FromSlash(bridge.CapabilityDocumentPath))
	loadedDoc := findCapabilityDoc(filepath.Dir(bridgeDir))
	if loadedDoc == "" || loadedDoc == treeDoc {
		return ""
	}
	installed, loaded := readPayloadDigest(treeDoc), readPayloadDigest(loadedDoc)
	if installed == loaded {
		return ""
	}
	return fmt.Sprintf("the host reports the plugin enabled, but the copy it loads (%s, payload %s) is not the one just installed (payload %s). Uninstall the plugin in the host and re-run apply",
		loadedDoc, orNone(shortDigest(loaded)), orNone(shortDigest(installed)))
}

func readPayloadDigest(docPath string) string {
	raw, err := fsutil.ReadFile(docPath)
	if err != nil {
		return ""
	}
	var doc bridge.CapabilityDoc
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return doc.PayloadDigest
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func applySeatPaths(s Step, e Entry, j *journal, d Detection) Entry {
	if len(s.Targets) != 1 {
		e.Outcome = OutcomeFailed
		e.Message = "agent path step requires exactly one frozen target"
		return e
	}
	path := s.Targets[0]
	j.seatPath = path
	if err := j.lockedBackup(path, seatpaths.Lock); err != nil {
		e.Outcome = OutcomeFailed
		e.Message = err.Error()
		return e
	}
	before := hashTarget(path)
	if err := seatpaths.Write(path, seatpaths.KeepStored(path, detectedSeatPaths(d))); err != nil {
		e.Outcome = OutcomeFailed
		e.Message = err.Error()
		return e
	}
	after := hashTarget(path)
	e.Targets = []Target{after}
	e.Outcome = outcomeFor(before, after)
	e.State = StatePresent
	e.Provenance.Method = MethodChecksum
	e.Provenance.Detail = "recorded detected absolute agent executables; PATH remains fallback"
	return e
}
