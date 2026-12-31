package setup

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
)

func expectedPayloadDigest(env Env, hostID string) (string, error) {
	if env.payloadDigest != nil {
		return env.payloadDigest(hostID)
	}
	return sourcePayloadDigest(hostID,
		func() (TreeSource, error) { return ResolvePayloadSource(env, "") },
		func() (TreeSource, error) { return ResolveCodexTreeSource(env, "") })
}

func sourcePayloadDigest(hostID string, payload, codexTree func() (TreeSource, error)) (string, error) {
	if _, hand := pluginpkg.HandMaintainedHosts[hostID]; hand {
		src, err := codexTree()
		if err != nil {
			return "", err
		}
		return checkedInTreeDigest(src.FS, hostID)
	}
	src, err := payload()
	if err != nil {
		return "", err
	}
	return pluginpkg.EmitDigest(src.FS, hostID)
}

func checkedInTreeDigest(tree fs.FS, host string) (string, error) {
	inst, ok := pluginpkg.Installers[host]
	if !ok {
		return "", fmt.Errorf("setup: host %q ships a checked-in tree but has no pluginpkg.Installers entry naming its plugin directory", host)
	}
	sub, err := fs.Sub(tree, path.Join(inst.MarketplaceRootRel, inst.PluginDirRel))
	if err != nil {
		return "", fmt.Errorf("setup: cannot open the %s plugin directory inside its marketplace tree: %w", host, err)
	}
	return pluginpkg.TreeDigest(sub)
}

func stampPayloadDigest(pluginDir, digest string) error {
	docPath := filepath.Join(pluginDir, filepath.FromSlash(bridge.CapabilityDocumentPath))
	raw, err := fsutil.ReadFile(docPath)
	if err != nil {
		return fmt.Errorf("setup: cannot read the installed capability document to stamp its payload digest: %w", err)
	}
	var doc bridge.CapabilityDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("setup: installed capability document %s is not valid JSON: %w", docPath, err)
	}
	doc.PayloadDigest = digest
	if err := doc.Validate(); err != nil {
		return fmt.Errorf("setup: installed capability document %s is invalid: %w", docPath, err)
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("setup: marshal capability document: %w", err)
	}
	out = append(out, '\n')
	if err := fsutil.WriteFile(docPath, out, 0o644); err != nil {
		return fmt.Errorf("setup: write capability document %s: %w", docPath, err)
	}
	return nil
}

func notePayloadDrift(env Env, h *HostDetection) {
	if h.BridgeState != StatePresent || h.Bridge == nil {
		return
	}
	want, err := expectedPayloadDigest(env, h.ID)
	if err != nil {
		h.Notes = append(h.Notes, fmt.Sprintf("payload digest not compared: %v", err))
		return
	}
	h.Bridge.ExpectedPayloadDigest = want
	if h.Bridge.PayloadDigest == want {
		return
	}
	h.Bridge.PayloadDrift = true
	h.BridgeState = StateStale
	if h.Bridge.PayloadDigest == "" {
		h.Notes = append(h.Notes, fmt.Sprintf("installed bridge carries no payload digest (installed before this driver tracked them); this build's is %s, so it will be replaced once", shortDigest(want)))
		return
	}
	h.Notes = append(h.Notes, fmt.Sprintf("installed bridge payload %s differs from this build's %s under the same contract %s; it will be replaced", shortDigest(h.Bridge.PayloadDigest), shortDigest(want), h.Bridge.ContractVersion))
}

func shortDigest(d string) string {
	const keep = len(pluginpkg.PayloadDigestPrefix) + 12
	if len(d) > keep {
		return d[:keep]
	}
	return d
}
