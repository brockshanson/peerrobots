package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
)

// ResetScope bounds what an uninstall may touch. The scopes are ordered
// narrowest first and a scope is a CEILING, not a selector: a wider scope
// includes every narrower one.
type ResetScope string

const (
	// ScopeBridges removes the peer bridge plugin trees peer-setup
	// installed into host plugin roots. The default, because it is the
	// narrowest scope that fixes the failure people actually hit — a
	// half-installed or stale bridge.
	ScopeBridges ResetScope = "bridges"
	// ScopeMCP additionally addresses the MCP server registration. The receipt includes a manual remedy.
	ScopeMCP ResetScope = "mcp"
	// ScopeAll is bridges plus mcp. It is deliberately NOT "everything
	// peer has ever written": the runtime binary and provider
	// credentials are outside every scope, including this one.
	ScopeAll ResetScope = "all"
)

// KnownResetScopes lists the scopes in ceiling order.
func KnownResetScopes() []ResetScope {
	return []ResetScope{ScopeBridges, ScopeMCP, ScopeAll}
}

// ParseResetScope validates a scope name. An unknown scope is an error and
// never a silent fall-back to the default: "--reset-scope evertyhing"
// quietly meaning "bridges" would be a removal the operator did not ask
// for, in the one verb where that matters most.
func ParseResetScope(s string) (ResetScope, error) {
	for _, k := range KnownResetScopes() {
		if ResetScope(s) == k {
			return k, nil
		}
	}
	names := make([]string, 0, len(KnownResetScopes()))
	for _, k := range KnownResetScopes() {
		names = append(names, string(k))
	}
	return "", fmt.Errorf("setup: unknown reset scope %q (want one of: %v)", s, names)
}

func (s ResetScope) includesBridges() bool { return true }

func (s ResetScope) includesMCP() bool { return s == ScopeMCP || s == ScopeAll }

// UninstallOptions configures one uninstall run.
type UninstallOptions struct {
	// Scope bounds what may be touched. Empty means ScopeBridges.
	Scope ResetScope
	// Apply performs the removal. FALSE — preview — is the default, and
	// that default is the whole "non-destructive by default" claim.
	Apply bool
	// Force removes a target whose checksum no longer matches the
	// receipt. Without it, a drifted target is refused and reported.
	Force   bool
	Receipt string
}

// ErrUninstallFailed reports that at least one removal was attempted and
// failed. Mirrors ErrApplyFailed: the receipt is still returned and still
// written, because a partial uninstall is exactly the state an operator
// needs a record of.
var ErrUninstallFailed = errors.New("setup: one or more removals failed")

var ErrUninstallRefused = errors.New("setup: one or more folders were not removed")

// Uninstall computes — and, with opts.Apply, performs — the bounded
// removal described by r, and returns a receipt recording it.
//
// IDEMPOTENCE. Running it twice is the acceptance criterion, and the
// second run reports OutcomeUnchanged rather than applied: a path that is
// already gone was not removed by this run. That distinction is the same
// one a prior defect got wrong (a second apply wrote identical bytes and
// still said "applied"), and it is what makes a receipt diff worth
// anything as evidence.
func Uninstall(env Env, r Receipt, opts UninstallOptions) (Receipt, error) {
	env = env.withDefaults()
	if opts.Scope == "" {
		opts.Scope = ScopeBridges
	}

	verb := "uninstall-preview"
	if opts.Apply {
		verb = "uninstall"
	}
	out := newReceipt(env, verb, nil)
	out.Preset = r.Preset

	failed, refused := false, false

	if opts.Scope.includesBridges() {
		for _, host := range bridgeHostsIn(r) {
			e := uninstallBridge(env, r, host, opts)
			if e.Outcome == OutcomeFailed {
				failed = true
			}
			if e.Outcome == OutcomeUnavailable {
				refused = true
			}
			out.Entries = append(out.Entries, e)
		}
		for _, e := range undoSavedVars(env, r, opts, failed || refused) {
			failed = failed || e.Outcome == OutcomeFailed
			out.Entries = append(out.Entries, e)
		}
	}
	if opts.Scope.includesMCP() {
		out.Entries = append(out.Entries, mcpRemovalIsManual(env, r))
	}

	if len(out.Entries) == 0 {
		out.Entries = append(out.Entries, Entry{
			Capability: CapRuntime,
			State:      StateAbsent,
			Outcome:    OutcomeUnchanged,
			Provenance: Provenance{Method: MethodNotVerified, At: env.Now().UTC().Format(time.RFC3339)},
			Message: "the receipt lists no bridge, so there is nothing to remove. " +
				"Remove the peer binary by hand.",
		})
	}

	if err := out.Freeze(); err != nil {
		return out, err
	}
	if failed {
		return out, ErrUninstallFailed
	}
	if refused && opts.Apply {
		return out, ErrUninstallRefused
	}
	return out, nil
}

func bridgeHostsIn(r Receipt) []string {
	seen := map[string]bool{}
	for _, e := range r.Entries {
		if e.Host == "" {
			continue
		}
		if hostIDForBridgeCapability(e.Capability) == "" {
			continue
		}
		seen[e.Host] = true
	}
	hosts := make([]string, 0, len(seen))
	for h := range seen {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	return hosts
}

func uninstallBridge(env Env, r Receipt, host string, opts UninstallOptions) Entry {
	cap := bridgeCapabilityForHost(host)
	e := Entry{
		Capability: cap,
		Host:       host,
		Provenance: Provenance{At: env.Now().UTC().Format(time.RFC3339)},
	}

	dir, err := bridgeRemovalPath(env, r, host)
	if err != nil {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = err.Error()
		return e
	}

	if filepath.Base(dir) != BridgePluginName {
		e.Outcome = OutcomeFailed
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf(
			"refusing to remove %s: it is not named %q. "+
				"This is a bug in peer-setup.", dir, BridgePluginName)
		return e
	}

	recorded, claim := recordedBridgeTarget(r, host, dir)
	if opts.Apply && claim != claimNone {
		unlock, err := LockBridgeOutput(dir)
		if err != nil {
			e.Outcome, e.State, e.Provenance.Method = OutcomeFailed, StateUnknown, MethodNotVerified
			e.Message = err.Error()
			return e
		}
		defer unlock()
	}
	current := hashTarget(dir)
	e.Targets = append(e.Targets, current)

	refuse := func(message string) Entry {
		e.Outcome = OutcomeUnavailable
		e.State = StateUnknown
		e.Provenance.Method = MethodChecksum
		e.Message = message
		return e
	}
	switch {
	case claim == claimNone && !receiptClaimsBridge(r, host):
		e.Outcome = OutcomeUnchanged
		e.State = StateUnknown
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("this receipt records no %s setup, so %s was left alone", host, dir)
		return e
	case claim == claimNone:
		return refuse(fmt.Sprintf(
			"this receipt does not list %s, so nothing was removed. "+
				"Use the receipt and the home and config folders you ran setup with. "+
				"If that receipt is gone, run peer-setup plan and apply again to write a new one.", dir))
	case claim == claimGone && !current.Missing:
		return refuse(fmt.Sprintf(
			"this receipt does not say setup installed what is now at %s, so it was kept. "+
				"If it is peer's, run peer-setup plan and apply again to write a new receipt.", dir))
	}

	proven := r.Verb == "apply" && recorded.SHA256 != "" && recorded.SHA256 == current.SHA256
	drifted := !current.Missing && !proven
	if drifted && !opts.Force {
		e.Outcome = OutcomeUnavailable
		e.State = StateStale
		e.Provenance.Method = MethodChecksum
		e.Provenance.Detail = fmt.Sprintf("receipt recorded sha256:%.12s, found sha256:%.12s", recorded.SHA256, current.SHA256)
		e.Message = fmt.Sprintf(
			"%s has changed since it was installed. "+
				"--force removes it anyway.", dir)
		return e
	}

	if !opts.Apply {
		e.Outcome = OutcomeUnchanged
		e.State = StatePresent
		e.Provenance.Method = MethodChecksum
		var detail string
		if current.Missing {
			e.State = StateAbsent
			e.Provenance.Method = MethodPresence
			detail = fmt.Sprintf("nothing at %s to remove.", dir)
		} else {
			detail = fmt.Sprintf("PREVIEW: would remove %s (%d bytes, sha256:%.12s).", dir, current.Bytes, current.SHA256)
		}
		detail += " " + previewUnregistration(host)
		if drifted {
			detail += " It has changed since it was installed; --force removes it anyway."
		}
		e.Provenance.Detail = detail
		return e
	}

	unreg := unregisterBridge(env, host, !current.Missing)
	if unreg.StillListed() {
		e.Outcome = OutcomeFailed
		e.State = StateUnhealthy
		e.Provenance.Method = MethodFunctional
		e.Provenance.Detail = unreg.Detail
		e.Message = unreg.Message
		return e
	}

	removedTree := false
	if !current.Missing {
		if err := os.RemoveAll(dir); err != nil {
			e.Outcome = OutcomeFailed
			e.State = StateUnknown
			e.Provenance.Method = MethodNotVerified
			e.Message = fmt.Sprintf("removing %s failed: %v", dir, err)
			return e
		}
		after := hashTarget(dir)
		e.Targets = []Target{after}
		if !after.Missing {
			e.Outcome = OutcomeFailed
			e.State = StateUnknown
			e.Provenance.Method = MethodChecksum
			e.Message = fmt.Sprintf("RemoveAll(%s) reported success but something is still there", dir)
			return e
		}
		removedTree = true
	}

	e.State = StateAbsent
	if removedTree || unreg.Changed() {
		e.Outcome = OutcomeApplied
		e.Reversed = true
	} else {
		e.Outcome = OutcomeUnchanged
	}

	switch {
	case unreg.After == pluginpkg.RegistrationAbsent:
		e.Provenance.Method = MethodFunctional
	case removedTree:
		e.Provenance.Method = MethodChecksum
	default:
		e.Provenance.Method = MethodPresence
	}

	treeDetail := fmt.Sprintf("nothing at %s; this run removed no tree", dir)
	if removedTree {
		treeDetail = fmt.Sprintf("removed %s (was %d bytes, sha256:%.12s)", dir, current.Bytes, current.SHA256)
	}
	e.Provenance.Detail = treeDetail
	if unreg.Detail != "" {
		e.Provenance.Detail += "; " + unreg.Detail
	}
	e.Message = unreg.Message
	return e
}

func previewUnregistration(host string) string {
	inst, ok := pluginpkg.Installers[host]
	if !ok || len(inst.Uninstall) == 0 {
		return fmt.Sprintf("%s has no known command to unregister a plugin.", host)
	}
	cmd := host
	if surface, ok := pluginpkg.Surfaces[host]; ok {
		cmd = surface.Command
	}
	return fmt.Sprintf("--apply runs `%s %s` and `%s %s`, then checks with `%s %s`.",
		cmd, strings.Join(inst.Args(inst.Uninstall, ""), " "),
		cmd, strings.Join(inst.Args(inst.MarketplaceRemove, ""), " "),
		cmd, strings.Join(inst.List, " "))
}

func bridgeRemovalPath(env Env, r Receipt, host string) (string, error) {
	_ = r
	return bridgeInstallDir(env, host)
}

type bridgeClaim int

const (
	claimNone bridgeClaim = iota
	claimGone
	claimInstalled
)

func recordedBridgeTarget(r Receipt, host, dir string) (Target, bridgeClaim) {
	for _, e := range r.Entries {
		if e.Host != host {
			continue
		}
		for _, t := range e.Targets {
			if t.Path != dir {
				continue
			}
			if t.Missing || e.Outcome == OutcomeRolledBack {
				return t, claimGone
			}
			return t, claimInstalled
		}
	}
	return Target{}, claimNone
}

func receiptClaimsBridge(r Receipt, host string) bool {
	for _, e := range r.Entries {
		if e.Host == host && hostIDForBridgeCapability(e.Capability) != "" &&
			(e.Outcome == OutcomeApplied || e.Outcome == OutcomeUnchanged || len(e.Targets) > 0) {
			return true
		}
	}
	return false
}

func mcpRemovalIsManual(env Env, r Receipt) Entry {
	e := Entry{
		Capability: CapMCP,
		State:      StateUnknown,
		Outcome:    OutcomeSkippedManual,
		Provenance: Provenance{
			Method: MethodNotVerified,
			At:     env.Now().UTC().Format(time.RFC3339),
			Detail: "the MCP registration is removed by hand",
		},
	}
	path := recordedMCPPath(r)
	if path == "" {
		e.Message = "remove peer's MCP server registration by hand: delete the \"peer\" entry from your host's MCP server config. " +
			"`peer-setup detect` names the file."
		return e
	}
	e.Targets = append(e.Targets, hashTarget(path))
	e.Message = fmt.Sprintf(
		"remove peer's MCP server registration by hand: delete the \"peer\" entry from %s", path)
	return e
}

func recordedMCPPath(r Receipt) string {
	for _, e := range r.Entries {
		if e.Capability != CapMCP {
			continue
		}
		for _, t := range e.Targets {
			if t.Path != "" {
				return t.Path
			}
		}
	}
	return ""
}

type hostUnregistration struct {
	// Supported reports that this host has measured removal verbs.
	Supported bool
	Ran       bool
	// Before and After are the host's own answers, either side of the
	// verbs. Both are Unknown when the host could not be asked.
	Before, After pluginpkg.Registration
	// Detail is receipt provenance; Message is operator-facing and is
	// non-empty only when something is left for a human to do.
	Detail, Message string
}

func (u hostUnregistration) StillListed() bool {
	return u.After == pluginpkg.RegistrationEnabled || u.After == pluginpkg.RegistrationDisabled
}

func (u hostUnregistration) Changed() bool {
	return u.Ran && u.Before != pluginpkg.RegistrationAbsent && u.After == pluginpkg.RegistrationAbsent
}

func unregisterBridge(env Env, host string, treePresent bool) hostUnregistration {
	u := hostUnregistration{Before: pluginpkg.RegistrationUnknown, After: pluginpkg.RegistrationUnknown}

	inst, ok := pluginpkg.Installers[host]
	if !ok || len(inst.Uninstall) == 0 {
		u.Detail = fmt.Sprintf("no known unregister command for %q", host)
		u.Message = fmt.Sprintf(
			"%s has no known command to unregister a plugin; %s may still list peer.", host, host)
		return u
	}
	u.Supported = true

	surface, ok := pluginpkg.Surfaces[host]
	if !ok {
		u.Detail = fmt.Sprintf("host %q has no pluginpkg.Surfaces entry", host)
		return u
	}
	commandPath, err := env.LookPath(surface.Command)
	if err != nil {
		u.Detail = fmt.Sprintf("%s is not on PATH", surface.Command)
		u.Message = fmt.Sprintf(
			"%s is not on PATH, so it may still list this plugin. "+
				"When %s is back, run `%s %s` then `%s %s`, and confirm with `%s %s`.",
			surface.Display, surface.Command,
			surface.Command, strings.Join(inst.Args(inst.Uninstall, ""), " "),
			surface.Command, strings.Join(inst.Args(inst.MarketplaceRemove, ""), " "),
			surface.Command, strings.Join(inst.List, " "))
		return u
	}

	ask := func() pluginpkg.Registration {
		out, err := env.Run(commandPath, inst.List...)
		if err != nil {
			return pluginpkg.RegistrationUnknown
		}
		reg, err := pluginpkg.ParseInstalled(inst.ListFormat, out, inst.PluginID())
		if err != nil {
			return pluginpkg.RegistrationUnknown
		}
		return reg
	}

	u.Before = ask()
	if u.Before == pluginpkg.RegistrationAbsent && !treePresent {
		u.After = u.Before
		u.Detail = fmt.Sprintf("%s already reports %s absent; this run un-registered nothing", surface.Display, inst.PluginID())
		return u
	}

	var ran []string
	runVerb := func(argv []string) {
		if len(argv) == 0 {
			return
		}
		u.Ran = true
		_, _ = env.Run(commandPath, argv...)
		ran = append(ran, surface.Command+" "+strings.Join(argv, " "))
	}
	if u.Before != pluginpkg.RegistrationAbsent {
		runVerb(inst.Args(inst.Uninstall, ""))
	}
	runVerb(inst.Args(inst.MarketplaceRemove, ""))

	u.After = ask()
	switch {
	case u.After == pluginpkg.RegistrationAbsent:
		u.Detail = fmt.Sprintf("ran `%s`; %s now reports %s absent", strings.Join(ran, "`, `"), surface.Display, inst.PluginID())
	case u.After == pluginpkg.RegistrationUnknown:
		u.Detail = fmt.Sprintf("ran `%s`; %s would not say what it has installed afterwards", strings.Join(ran, "`, `"), surface.Display)
		u.Message = fmt.Sprintf(
			"%s ran its removal commands, but %s did not answer `%s %s` afterwards; it may still list this plugin. "+
				"Check it by hand.",
			surface.Command, surface.Display, surface.Command, strings.Join(inst.List, " "))
	default:
		u.Detail = fmt.Sprintf("ran `%s`; %s still reports %s %s", strings.Join(ran, "`, `"), surface.Display, inst.PluginID(), u.After)
		u.Message = fmt.Sprintf(
			"%s still lists %s after its removal commands ran, so its files were kept. Check with `%s %s`, then run uninstall again.",
			surface.Display, inst.PluginID(), surface.Command, strings.Join(inst.List, " "))
	}
	return u
}
