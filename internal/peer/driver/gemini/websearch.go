package gemini

import (
	"fmt"
	"runtime"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/sitepipe"
)

const webSearchTool = "search_web"

const webAgentDescription = "Driver-authored peer-fenced agent (omission): an explicit tools allowlist adds web search and omits every tool that opens a page."

var _ driver.WebSearcher = (*Driver)(nil)

func (d *Driver) CanSearchWeb() bool {
	return omissionAgentShipped && (tmpdirPlatform == "darwin" || tmpdirPlatform == "linux" || tmpdirPlatform == "windows")
}

func (d *Driver) SearchWeb() bool {
	d.web = d.CanSearchWeb()
	return d.web
}

func (d *Driver) shellOff() bool { return d.web && tmpdirPlatform == "windows" }

func (d *Driver) claimShellOff(ceiling fence.Ceiling) {
	secrets := ceiling[fence.SlatSecrets]
	if !d.shellOff() || secrets.HonorReason != fence.ReasonUnbuilt {
		return
	}
	claim := windowsGeminiConfirmed[fence.SlatSecrets]
	secrets.Enforcement, secrets.HonorReason = fence.Enforced, ""
	secrets.Summary, secrets.How = claim.summary, claim.how+"; with web search on, agy gets no tool that runs a command"
	secrets.Detail = fence.Detail(claim.detail + ". MEASURED 2026-12-24, agy 1.6.4, windows/amd64, against a scripted local model: " +
		"under the search tool list a forced run_command came back \"unknown tool\"")
	ceiling[fence.SlatSecrets] = secrets
}

func (s *scopedHome) offerWebSearch(on bool) error {
	if !on {
		return nil
	}
	s.web = true
	if err := fsutil.WriteFile(s.AgentPath, agentText(s.Mode, s.AgentID, true), 0o600); err != nil {
		return fmt.Errorf("gemini: offer web search: %w", err)
	}
	return nil
}

func (d *Driver) grant(req fence.Request, ceiling fence.Ceiling) (fence.Profile, error) {
	granted, err := fence.Grant(req, ceiling)
	if err == nil && d.web {
		granted.OpenWebSearch("gemini", "the custom agent's closed tool list adds "+webSearchTool+", which Google runs, and still leaves out page reading, the browser and subagents")
	}
	if err == nil {
		held := jobFenceName + " refuses every other connection"
		if d.viewLimit {
			held = "agy's shell sandbox gives them no other network"
		}
		if d.agyLimit {
			held = sitepipe.HeldBy
		}
		granted.OpenSites("gemini", d.sites, "commands can connect only to a proxy that peer runs for this job, which allows the listed names on port 443 at public addresses; "+held)
	}
	return granted, err
}

var _ driver.LimitResetter = (*Driver)(nil)

func (d *Driver) ResetLimits() {
	d.web, d.viewLimit, d.agyLimit, d.projectReads, d.sites = false, false, false, false, nil
	d.plainJob = d.cfg.OwnFence && runtime.GOOS == "darwin" && d.CanLimitJobReads()
	d.jobFence = d.plainJob
}
