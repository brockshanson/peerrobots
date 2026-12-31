package copilot

import "github.com/peerrobots/peerrobots/internal/peer/fence"

const (
	jobHow = "peer runs all of Copilot inside peer's own macOS sandbox, which lets only Copilot's own program use its sign-in and the network. " +
		"Before each job peer checks this with the installed Copilot, against a stand-in for the model"
	jobDetail = "docs/adr/0025-copilot-job-fence.md. MEASURED 2026-12-26, macOS 27.3, copilot 1.0.121, against a scripted local model: " +
		"TestJobFenceHoldsWithCopilotsOwnChecksOff, TestJobFenceHiresWorkAndContinue, TestHireCommandsReachOnlyNamedSites"
)

func (d *Driver) claimJob(ceiling fence.Ceiling) {
	secrets := copilotHireSecretsProfile(d.hireEnvRehearsal())
	if secrets.Enforcement == fence.Enforced {
		secrets.Summary = "Enforced: the agent gets only an allowlist of environment variables, and its commands cannot read your other programs' variables or command lines."
		secrets.How += "; " + jobHow
		secrets.Detail = fence.Detail(jobDetail)
	}
	ceiling[fence.SlatSecrets] = secrets
	ceiling[fence.SlatFS] = fence.SlatProfile{Mode: "worktree", Enforcement: fence.Enforced, Detail: fence.Detail(jobDetail),
		Summary: "Enforced: commands and file edits can write only inside the hire's worktree.", How: jobHow}
	ceiling[fence.SlatServices] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Detail: fence.Detail(jobDetail),
		Summary: "Enforced: the hire shell cannot connect to services on this machine.", How: jobHow}
	ceiling[fence.SlatLedger] = fence.SlatProfile{Mode: "write", Enforcement: fence.Brokered, Detail: fence.Detail(jobDetail),
		Summary: "Brokered: the agent proposes ledger changes; peer applies them.", How: jobHow}
	net := copilotDarwinHireNetProfile()
	net.How, net.Detail = jobHow, fence.Detail(jobDetail)
	for i, sub := range net.SubClaims {
		if sub.Name == fence.SubNetLocal {
			net.SubClaims[i].How, net.SubClaims[i].Detail = jobHow, net.Detail
		}
	}
	ceiling[fence.SlatNet] = net
}
