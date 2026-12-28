package setup

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/mcpinstall"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
)

// VerifyOptions configures one verify run.
type VerifyOptions struct {
	// Capabilities limits the run. Empty means "whatever the prior
	// receipt recorded", and failing that, the recommended preset — so
	// `peer-setup verify` with no arguments answers the question an
	// operator actually has ("is what I installed working?") rather than
	// requiring them to restate it.
	Capabilities []Capability

	// Preset selects capabilities when there is no prior receipt.
	Preset Preset
}

// Verify proves capabilities by USING them.
//
// This follows OpenClaw's mechanism: test candidates with a real call, not
// a presence check. The distinction is not academic
// — StateUnauthorized and StateUnhealthy are unreachable by inspection,
// and State.ProbeOnly() pins that. Detection can tell you a host CLI is on
// PATH; only calling it can tell you it is on PATH and refusing you.
//
// Every probe here is a version or capability query against a binary the
// operator already installed. None of them make a provider call, none of
// them spend quota, and none of them read or move credential material —
// they observe whether a credential WORKS by whether the tool answers.
func Verify(env Env, opts VerifyOptions) (Receipt, error) {
	env = env.withDefaults()
	env.Probe = true

	d, err := Detect(env)
	if err != nil {
		return Receipt{}, fmt.Errorf("setup: verify: detect: %w", err)
	}

	caps := opts.Capabilities
	if len(caps) == 0 {
		preset := opts.Preset
		if preset == "" {
			preset, _ = Recommend(d)
		}
		caps = CapabilitiesFor(preset, d)
		opts.Preset = preset
	}
	sort.Slice(caps, func(i, j int) bool { return caps[i] < caps[j] })

	r := newReceipt(env, "verify", nil)
	for _, c := range caps {
		if c == CapMCP {
			hosts := bridgeMCPVerifyHosts(opts, caps)
			if len(hosts) > 0 {
				e := Entry{Capability: CapMCP, Provenance: Provenance{At: env.Now().UTC().Format("2006-01-02T15:04:05Z")}}
				var reasons []string
				for _, host := range hosts {
					e = confirmBridgeMCP(env, d, host, e)
					if e.State == StatePresent {
						break
					}
					reasons = append(reasons, host+": "+e.Message)
				}
				if e.State != StatePresent {
					e.Message = strings.Join(reasons, "; ")
				}
				r.Entries = append(r.Entries, e)
				continue
			}
		}
		r.Entries = append(r.Entries, verifyCapability(env, d, c))
	}
	if err := r.Freeze(); err != nil {
		return r, err
	}
	return r, nil
}

func verifyCapability(env Env, d Detection, c Capability) Entry {
	now := env.Now().UTC().Format("2006-01-02T15:04:05Z")
	e := Entry{Capability: c, Provenance: Provenance{At: now}}

	switch c {
	case CapRuntime:
		return verifyRuntime(env, d, e)
	case CapMCP:
		return verifyMCP(env, d, e)
	}

	if hostID := hostIDForBridgeCapability(c); hostID != "" {
		e.Host = hostID
		return verifyBridge(env, d, hostID, e)
	}

	e.State = StateUnknown
	e.Outcome = OutcomeUnavailable
	e.Provenance.Method = MethodNotVerified
	e.Message = fmt.Sprintf("no verification probe is defined for capability %q", c)
	return e
}

func verifyRuntime(env Env, d Detection, e Entry) Entry {
	if d.Runtime.State != StatePresent || d.Runtime.Path == "" {
		e.State = d.Runtime.State
		e.Outcome = OutcomeUnavailable
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = "no peer binary on PATH to call"
		e.Message = "install peer from a clean checkout of a release tag (`make install`)"
		return e
	}

	p := probe(env, d.Runtime.Path, "version", "--json")
	e.Provenance = p.provenance(e.Provenance.At)
	e.Targets = append(e.Targets, hashTarget(d.Runtime.Path))

	switch {
	case p.err != nil && p.exitCode == nil:
		e.State = StateUnavailable
		e.Outcome = OutcomeUnavailable
		e.Message = fmt.Sprintf("peer at %s could not be executed: %v", d.Runtime.Path, p.err)
	case p.exitCode != nil && *p.exitCode != 0:
		e.State = StateUnhealthy
		e.Outcome = OutcomeFailed
		e.Message = fmt.Sprintf("peer at %s is installed but `peer version --json` exited %d", d.Runtime.Path, *p.exitCode)
	case !strings.Contains(p.output, "\"version\""):
		e.State = StateUnhealthy
		e.Outcome = OutcomeFailed
		e.Message = fmt.Sprintf("peer at %s answered `version --json` without a version field", d.Runtime.Path)
	default:
		e.State = StatePresent
		e.Outcome = OutcomeUnchanged
		e.Message = fmt.Sprintf("peer %s at %s answered its own version query", d.Runtime.Version, d.Runtime.Path)
	}
	return e
}

func verifyMCP(env Env, d Detection, e Entry) Entry {
	command, _ := resolvePeerCommand(env, d)
	res, err := mcpDryRun(env, command)
	if err != nil {
		e.State = StateUnavailable
		e.Outcome = OutcomeUnavailable
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("MCP registration could not be read: %v", err)
		return e
	}
	e.Provenance.Method = MethodChecksum
	switch res.outcome {
	case "no-config":
		e.Provenance.Method = MethodNotVerified
		e.State = StateUnavailable
		e.Outcome = OutcomeUnavailable
		e.Provenance.Detail = "MCP registration is manual on this host"
		e.Message = res.message
	case "unchanged":
		e.State = StatePresent
		e.Outcome = OutcomeUnchanged
		e.Provenance.Detail = fmt.Sprintf("MCP server %q registered and matching in %s", res.serverName, res.configPath)
		e.Targets = append(e.Targets, hashTarget(res.configPath))
	default:
		e.State = StateAbsent
		e.Outcome = OutcomeUnavailable
		e.Provenance.Detail = "the registration is absent or differs from what this build would write"
		e.Message = fmt.Sprintf("run `peer-setup apply` to register %q in %s", res.serverName, res.configPath)
		e.Targets = append(e.Targets, hashTarget(res.configPath))
	}
	return e
}

func verifyBridge(env Env, d Detection, hostID string, e Entry) Entry {
	surface, ok := pluginpkg.Surfaces[hostID]
	if !ok {
		e.State = StateUnknown
		e.Outcome = OutcomeUnavailable
		e.Provenance.Method = MethodNotVerified
		e.Message = fmt.Sprintf("host %q has no pluginpkg.Surfaces entry", hostID)
		return e
	}

	var host HostDetection
	for _, h := range d.Hosts {
		if h.ID == hostID {
			host = h
			break
		}
	}

	if host.State != StatePresent || host.CommandPath == "" {
		e.State = host.State
		e.Outcome = OutcomeUnavailable
		e.Provenance.Method = MethodNotVerified
		e.Provenance.Detail = fmt.Sprintf("%s CLI is %s on this machine", surface.Display, host.State)
		e.Message = fmt.Sprintf("install the %s CLI before verifying its bridge", surface.Display)
		return e
	}

	p := probe(env, host.CommandPath, surface.VersionArgs...)
	e.Provenance = p.provenance(e.Provenance.At)
	state, outcome, msg := classify(p, surface.Display, host.CommandPath)
	if state != StatePresent {
		e.State = state
		e.Outcome = outcome
		e.Message = msg
		return e
	}

	switch host.BridgeState {
	case StatePresent:
		return verifyBridgeRegistration(surface, hostID, host, e)
	case StateAbsent, StateUnknown:
		e.State = host.BridgeState
		e.Outcome = OutcomeUnavailable
		e.Provenance.Method = MethodDocument
		e.Provenance.Detail = fmt.Sprintf("%s is healthy, but no peer bridge capability document was found inside it", surface.Display)
		e.Message = "run `peer-setup apply` to install the bridge"
	default:
		e.State = host.BridgeState
		e.Outcome = OutcomeFailed
		e.Provenance.Method = MethodDocument
		e.Provenance.Detail = fmt.Sprintf("%s is healthy; its bridge document is %s", surface.Display, host.BridgeState)
		if host.Bridge != nil {
			e.Message = fmt.Sprintf("installed contract %s, this build ships %s (skew %s); run `peer-setup apply` to replace it",
				host.Bridge.ContractVersion, contractVersionOfThisBuild(), host.Bridge.Skew)
			if host.Bridge.PayloadDrift {
				e.Message = fmt.Sprintf("installed bridge payload %s is not the one this build ships (%s), under the same contract %s; run `peer-setup plan` and `peer-setup apply` to replace it (if you installed it on purpose with --payload or --codex-tree, set $%s or $%s to that directory and verify again)",
					orNone(shortDigest(host.Bridge.PayloadDigest)), shortDigest(host.Bridge.ExpectedPayloadDigest), host.Bridge.ContractVersion, PayloadEnvVar, CodexTreeEnvVar)
			}
			e.Targets = append(e.Targets, hashTarget(host.Bridge.CapabilityDocPath))
		}
	}
	return e
}

type mcpStatus struct {
	outcome    string
	serverName string
	configPath string
	message    string
}

func mcpDryRun(env Env, peerCommand string) (mcpStatus, error) {
	res, err := mcpinstall.Install(mcpinstall.Options{
		Getenv:      env.Getenv,
		HomeDir:     env.HomeDir,
		PeerCommand: peerCommand,
		DryRun:      true,
	})
	if err != nil {
		return mcpStatus{}, err
	}
	return mcpStatus{
		outcome:    string(res.Outcome),
		serverName: res.ServerName,
		configPath: res.ConfigPath,
		message:    res.Message,
	}, nil
}

type probeResult struct {
	argv     []string
	output   string
	exitCode *int
	err      error
}

func (p probeResult) provenance(at string) Provenance {
	return Provenance{
		Method:   MethodFunctional,
		At:       at,
		Command:  p.argv,
		ExitCode: p.exitCode,
		Evidence: boundEvidence(strings.TrimSpace(p.output)),
	}
}

func probe(env Env, name string, args ...string) probeResult {
	env = env.withDefaults()
	p := probeResult{argv: append([]string{name}, args...)}
	out, err := env.Run(name, args...)
	p.output = string(out)
	p.err = err
	if err == nil {
		zero := 0
		p.exitCode = &zero
		return p
	}
	var ee *exec.ExitError
	if ok := asExitError(err, &ee); ok {
		code := ee.ExitCode()
		p.exitCode = &code
	}
	return p
}

func asExitError(err error, target **exec.ExitError) bool {
	for err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			*target = ee
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

var authRefusalMarkers = []string{
	"oauth session expired",
	"failed to authenticate",
	"ineligibletiererror",
	"migrate to antigravity",
	"usage credits required",
	"not logged in",
	"please log in",
	"please login",
	"unauthorized",
	"authentication failed",
	"401",
}

func classify(p probeResult, display, path string) (State, Outcome, string) {
	if p.err != nil && p.exitCode == nil {
		return StateUnavailable, OutcomeUnavailable,
			fmt.Sprintf("%s at %s could not be executed: %v", display, path, p.err)
	}
	if p.exitCode != nil && *p.exitCode == 0 {
		return StatePresent, OutcomeUnchanged,
			fmt.Sprintf("%s at %s answered its version query", display, path)
	}

	lower := strings.ToLower(p.output)
	for _, m := range authRefusalMarkers {
		if strings.Contains(lower, m) {
			return StateUnauthorized, OutcomeUnavailable,
				fmt.Sprintf("%s is installed but not signed in; sign in with %s", display, display)
		}
	}
	code := -1
	if p.exitCode != nil {
		code = *p.exitCode
	}
	return StateUnhealthy, OutcomeFailed,
		fmt.Sprintf("%s at %s is installed and failing its own version query (exit %d)", display, path, code)
}

func verifyBridgeRegistration(surface pluginpkg.Surface, hostID string, host HostDetection, e Entry) Entry {
	docTarget := hashTarget(host.Bridge.CapabilityDocPath)
	inst, ok := pluginpkg.Installers[hostID]
	if !ok {
		e.State = StateUnknown
		e.Outcome = OutcomeUnavailable
		e.Provenance.Method = MethodDocument
		e.Provenance.Detail = fmt.Sprintf("%s's bridge is valid (contract %s), but %s has no known command to list plugins", surface.Display, host.Bridge.ContractVersion, surface.Display)
		e.Message = fmt.Sprintf("the %s bridge is on disk; whether %s loads it is unknown", surface.Display, surface.Display)
		e.Targets = append(e.Targets, docTarget)
		return e
	}

	e.Targets = append(e.Targets, docTarget)
	switch host.BridgeRegistration {
	case pluginpkg.RegistrationEnabled:
		e.State = StatePresent
		e.Outcome = OutcomeUnchanged
		e.Provenance.Method = MethodFunctional
		e.Provenance.Detail = fmt.Sprintf("%s answered its version query, its bridge document meets the contract floor at %s, and %s reports %s installed and enabled", surface.Display, host.Bridge.ContractVersion, surface.Display, inst.PluginID())
	case pluginpkg.RegistrationDisabled:
		e.State = StateUnhealthy
		e.Outcome = OutcomeFailed
		e.Provenance.Method = MethodFunctional
		e.Provenance.Detail = fmt.Sprintf("%s reports %s installed but disabled", surface.Display, inst.PluginID())
		e.Message = fmt.Sprintf("%s will not load %s until it is enabled; run `peer-setup apply` or enable it in %s", surface.Display, inst.PluginID(), surface.Display)
	case pluginpkg.RegistrationAbsent:
		e.State = StateAbsent
		e.Outcome = OutcomeFailed
		e.Provenance.Method = MethodFunctional
		e.Provenance.Detail = fmt.Sprintf("a valid bridge capability document is present under %s's config directory, but %s does not list %s as installed", surface.Display, surface.Display, inst.PluginID())
		e.Message = fmt.Sprintf("the bridge is on disk but %s will not load it; `peer-setup apply` registers it", surface.Display)
	default:
		e.State = StateUnknown
		e.Outcome = OutcomeUnavailable
		e.Provenance.Method = MethodDocument
		e.Provenance.Detail = fmt.Sprintf("%s's bridge document meets the contract floor at %s, but %s did not report what it has installed", surface.Display, host.Bridge.ContractVersion, surface.Display)
		e.Message = fmt.Sprintf("could not determine whether %s loads the bridge", surface.Display)
	}
	return e
}
