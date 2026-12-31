package setup

import (
	"encoding/json"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"io/fs"
	"path/filepath"
	"sort"
)

func bridgeMCPInstallable(d Detection, host string) bool {
	if _, ok := pluginpkg.Installers[host]; !ok {
		return false
	}
	for _, h := range d.Hosts {
		if h.ID == host {
			return h.State == StatePresent
		}
	}
	return false
}

// The callable peer stanza is the contract; host timeout/env annotations may vary.
func checkPeerMCP(data []byte) error {
	var doc struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("invalid MCP configuration: %w", err)
	}
	peer, ok := doc.Servers["peer"]
	if !ok || (peer.Command != "peer" && !filepath.IsAbs(peer.Command)) || len(peer.Args) != 1 || peer.Args[0] != "mcp-serve" {
		return fmt.Errorf("MCP configuration lacks matching peer mcp-serve stanza")
	}
	return nil
}

func checkCodexMCPManifest(data []byte) error {
	var doc struct {
		MCP string `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("invalid Codex plugin manifest: %w", err)
	}
	if doc.MCP != "./.mcp.json" && doc.MCP != ".mcp.json" {
		return fmt.Errorf("Codex plugin manifest does not load its peer MCP configuration")
	}
	return nil
}

func preflightBridgeMCP(env Env, pl Plan, opts *ApplyOptions) error {
	for _, s := range pl.Steps {
		if s.Kind != "mcp_bridge_confirm" {
			continue
		}
		var source TreeSource
		var err error
		file := "mcp-servers.json"
		switch s.Host {
		case "claude":
			source, err = ResolvePayloadSource(env, opts.PayloadDir)
			opts.payloadSource = &source
		case "codex":
			source, err = ResolveCodexTreeSource(env, opts.CodexTreeDir)
			opts.codexSource = &source
			file = "marketplace/peer/.mcp.json"
		default:
			return fmt.Errorf("unsupported MCP bridge host %q", s.Host)
		}
		if err != nil {
			return err
		}
		if s.Host == "codex" {
			manifest, err := fs.ReadFile(source.FS, "marketplace/peer/.codex-plugin/plugin.json")
			if err != nil {
				return err
			}
			if err := checkCodexMCPManifest(manifest); err != nil {
				return err
			}
		}
		data, err := fs.ReadFile(source.FS, file)
		if err != nil {
			return fmt.Errorf("bridge MCP preflight %s: %w", s.Host, err)
		}
		if err := checkPeerMCP(data); err != nil {
			return fmt.Errorf("bridge MCP preflight %s: %w", s.Host, err)
		}
	}
	return nil
}
func resolvedPayload(env Env, opts ApplyOptions) (TreeSource, error) {
	if opts.payloadSource != nil {
		return *opts.payloadSource, nil
	}
	return ResolvePayloadSource(env, opts.PayloadDir)
}
func resolvedCodex(env Env, opts ApplyOptions) (TreeSource, error) {
	if opts.codexSource != nil {
		return *opts.codexSource, nil
	}
	return ResolveCodexTreeSource(env, opts.CodexTreeDir)
}

func confirmBridgeMCP(env Env, d Detection, host string, e Entry) Entry {
	e.Host = host
	e.Targets = nil
	e.State, e.Outcome = StateUnavailable, OutcomeUnavailable
	e.Provenance.Method = MethodNotVerified
	e.Provenance.Detail = "bridge MCP registration not confirmed"
	for _, h := range d.Hosts {
		if h.ID != host {
			continue
		}
		if h.State != StatePresent || h.BridgeRegistration != pluginpkg.RegistrationEnabled {
			e.Message = fmt.Sprintf("%s bridge registration is not enabled (host=%s registration=%s)", host, h.State, h.BridgeRegistration)
			return e
		}
		inst, ok := pluginpkg.Installers[host]
		if !ok {
			break
		}
		dir, err := bridgeInstallDir(env, host)
		if err != nil {
			e.Message = err.Error()
			return e
		}
		file := filepath.Join(dir, filepath.FromSlash(inst.MarketplaceRootRel), filepath.FromSlash(inst.PluginDirRel), ".mcp.json")
		if host == "codex" {
			manifest, err := fsutil.ReadFile(filepath.Join(filepath.Dir(file), ".codex-plugin/plugin.json"))
			if err == nil {
				err = checkCodexMCPManifest(manifest)
			}
			if err != nil {
				e.Message = err.Error()
				return e
			}
		}
		data, err := fsutil.ReadFile(file)
		if err == nil {
			err = checkPeerMCP(data)
		}
		if err != nil {
			e.Message = err.Error()
			return e
		}
		e.Targets = []Target{hashTarget(file)}
		e.State, e.Outcome = StatePresent, OutcomeUnchanged
		e.Provenance.Method = MethodChecksum
		e.Provenance.Detail = "installed peer MCP stanza matches and host bridge registration is enabled"
		e.Message = "The enabled " + host + " bridge supplies peer MCP registration; MCP server function was not exercised."
		return e
	}
	e.Message = "no eligible " + host + " bridge found"
	return e
}

func bridgeMCPVerifyHosts(opts VerifyOptions, caps []Capability) []string {
	if opts.Preset == PresetStandalone {
		return nil
	}
	if opts.Preset == PresetClaude || opts.Preset == PresetCodex {
		return []string{string(opts.Preset)}
	}
	var hosts []string
	for _, c := range caps {
		host := hostIDForBridgeCapability(c)
		if host == "claude" || host == "codex" {
			hosts = append(hosts, host)
		}
	}
	sort.Strings(hosts)
	return hosts
}
