package codex

import (
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/sitepipe"
)

const webSearchFlag = `web_search="cached"`

const shellOmitFlag = "features.shell_tool=false"

var _ driver.WebSearcher = (*Driver)(nil)

func (d *Driver) CanSearchWeb() bool {
	switch d.targetPlatform() {
	case "darwin", "linux", "windows":
		return true
	}
	return false
}

func (d *Driver) SearchWeb() bool {
	d.web = d.CanSearchWeb()
	return d.web
}

func (d *Driver) toolArgs() []string {
	if !d.web {
		return toolOmissionArgs()
	}
	args := toolArgs(webSearchFlag)
	if d.shellOff() {
		args = append(args, "-c", shellOmitFlag)
	}
	return args
}

func (d *Driver) shellOff() bool { return d.web && d.targetPlatform() == "windows" }

func (d *Driver) claimShellOff(ceiling fence.Ceiling) {
	if !d.shellOff() {
		return
	}
	secrets := codexSecretsSlat(d.envRehearsal(), d.cfg.WorkspaceWrite)
	if secrets.Enforcement == fence.Enforced {
		secrets.How += "; " + shellOmitFlag + " leaves the agent no way to run a command that reads variables peer did not pass"
		secrets.Detail = fence.Detail(*secrets.Detail + ". MEASURED 2026-12-24, codex-cli 0.177.3, windows/amd64, against a scripted local model: " +
			"exec_command ran with the shell on, and under " + shellOmitFlag + " it was not a function and a spawned agent was not offered it")
	}
	ceiling[fence.SlatSecrets] = secrets
}

func (d *Driver) grant(req fence.Request, ceiling fence.Ceiling) (fence.Profile, error) {
	granted, err := fence.Grant(req, ceiling)
	if err == nil && d.web {
		granted.OpenWebSearch("codex", strings.Join(d.toolArgs(), " ")+" offers codex's hosted web search, answered from OpenAI's index")
	}
	if err == nil {
		held := "codex's network proxy lets commands reach only the listed names, and sends them on through peer's proxy, which allows only port 443 on public addresses"
		if d.targetPlatform() == "windows" {
			held = "commands can connect only to a proxy that peer runs for this job, which allows the listed names on port 443 at public addresses; " + sitepipe.HeldBy
		}
		granted.OpenSites("codex", d.sites, held)
	}
	return granted, err
}

var _ driver.LimitResetter = (*Driver)(nil)

func (d *Driver) ResetLimits() {
	d.web, d.limitReads, d.limitSecrets, d.ownFence, d.jobReads, d.projectReads, d.sites = false, false, false, false, false, false, nil
}
