package claude

import (
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const webSearchTool = "WebSearch"

var _ driver.WebSearcher = (*Driver)(nil)

func (d *Driver) CanSearchWeb() bool { return d.HidesFiles() }

func (d *Driver) SearchWeb() bool {
	d.web = d.CanSearchWeb()
	return d.web
}

func (d *Driver) toolArgs() []string {
	if d.web {
		return toolArgs(toolsFlagValue + "," + webSearchTool)
	}
	return toolClosureArgs()
}

func offeredTools(args []string) []string {
	offered := expectedRosterTools
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if tools, ok := strings.CutPrefix(arg, "--tools="); ok {
			offered = strings.Split(tools, ",")
		}
	}
	return offered
}

func (d *Driver) grant(req fence.Request, ceiling fence.Ceiling) (fence.Profile, error) {
	granted, err := fence.Grant(req, ceiling)
	if err == nil && d.web {
		granted.OpenWebSearch("claude", "the closed list "+strings.Join(d.toolArgs(), " ")+" adds WebSearch, which Anthropic runs, and still leaves out WebFetch and every shell")
	}
	return granted, err
}

var _ driver.LimitResetter = (*Driver)(nil)

func (d *Driver) ResetLimits() { d.web, d.projectReads = false, false }
