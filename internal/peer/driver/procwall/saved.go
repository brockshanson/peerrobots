package procwall

import (
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/savedvars"
)

// CheckSaved refuses while a sandboxed command on Windows can read the
// variables saved for the account. Tests replace it.
var CheckSaved = func() error { return savedvars.System.Check() }

const sandboxWall = "MEASURED 2026-12-24, Windows 11: a command inside codex-cli 0.177.3's mxc sandbox and one inside agy 1.6.4's were refused when they opened another process. Both could read HKCU\\Environment, and neither could read a planted variable in the session's list, where peer-setup windows puts them"

func windowsClaim(p fence.SlatProfile) fence.SlatProfile {
	p.Detail = withDetail(p.Detail, sandboxWall)
	err := CheckSaved()
	if err == nil {
		p.How += "; its commands cannot read your other programs' environment variables or the ones saved for your Windows account, which peer checks before each turn. They can read Path, the temporary folders and what those use, and the variables saved for the whole PC"
		return p
	}
	p.Enforcement, p.HonorReason = fence.Honor, fence.ReasonUnbuilt
	p.Summary = fence.UnenforcedSummary(fence.SlatSecrets, "a command the agent runs on Windows can read the environment variables saved for your Windows account, such as with setx")
	p.How += "; " + err.Error()
	return p
}
