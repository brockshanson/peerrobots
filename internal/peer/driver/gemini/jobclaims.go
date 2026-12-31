package gemini

import (
	"fmt"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const jobFenceName = "peer's own Seatbelt profile (gemini_job.sb)"

var jobFenceMeasurement = fmt.Sprintf("agy's --sandbox is off in this launch. MEASURED 2026-12-24 on macOS arm64 with agy %s: "+
	"two live hires and a follow-up, and TestCommandsInAJobCanBuildGoAndReachNothingElse, which runs each probe with and without the profile. "+
	"peer runs CheckDarwinJobRules on this machine before each launch (docs/adr/0020).", agyJobFenceMeasured)

var jobFenceTexts = map[fence.Slat]geminiText{
	fence.SlatFS: {
		summary: "Enforced: the agent can write only inside its engagement worktree, and can open only files there, the repository's git folder, its Go modules and system folders.",
		how:     jobFenceName + " refuses other reads and writes to every command; agy itself can also use its own scoped home and the keychain",
	},
	fence.SlatLedger: {
		summary: geminiLedgerBrokeredText.summary,
		how:     "the agent writes intents to " + bead.IntentFileName + " in its worktree; peer applies them on harvest, and " + jobFenceName + " refuses the ledger server's connection",
	},
	fence.SlatServices: {
		summary: "Enforced: commands the agent runs cannot connect to localhost TCP ports or to Unix sockets.",
		how:     jobFenceName + " refuses every connection by a command; agy itself can reach only peer's local proxy",
	},
	fence.SlatNet: {
		summary: geminiNetOmittedText.summary,
		how:     jobFenceName + " refuses every connection by a command, and peer's proxy allows agy only the Google hosts it needs; agy's web tools are left out by a custom agent",
	},
}

var askFenceText = geminiText{
	summary: "Enforced: the agent can write only inside its engagement folder, and can open only files there, installed programs and system folders.",
	how:     jobFenceTexts[fence.SlatFS].how,
}

var plainJobTexts = map[fence.Slat]geminiText{
	fence.SlatFS: {
		summary: "Enforced: the agent can write only inside its engagement worktree, and can open only files there, the repository's git folder, its Go modules, installed programs and system folders.",
		how:     jobFenceTexts[fence.SlatFS].how,
	},
	fence.SlatServices: {
		summary: jobFenceTexts[fence.SlatServices].summary,
		how:     jobFenceName + " refuses every connection by a command; a command can listen on a localhost port, and agy's own connections are not limited",
	},
	fence.SlatNet: {
		summary: geminiNetOmittedText.summary,
		how:     jobFenceName + " refuses every connection by a command; agy's own connections are not limited, and its web tools are left out by a custom agent",
	},
}

func jobFenceText(c fence.Ceiling, ask, plain, project bool) fence.Ceiling {
	if p := c[fence.SlatSecrets]; c[fence.SlatFS].Enforcement == fence.Enforced && p.HonorReason == fence.ReasonUnbuilt {
		p.Enforcement, p.HonorReason, p.Summary = fence.Enforced, "", geminiSecretsSummary
		p.How = geminiSecretsHow() + "; " + jobFenceName + " refuses a command that asks for another program's environment"
		p.Detail = fence.Detail(jobFenceMeasurement)
		c[fence.SlatSecrets] = p
	}
	for slat, text := range jobFenceTexts {
		if ask && slat == fence.SlatFS {
			text = askFenceText
		}
		if wider, ok := plainJobTexts[slat]; ok && plain {
			text = wider
		}
		if project && slat == fence.SlatFS {
			text.summary = projectSummary
		}
		p := c[slat]
		if p.Enforcement != fence.Enforced && p.Enforcement != fence.Brokered {
			continue
		}
		p.Summary, p.How, p.Detail = text.summary, text.how, fence.Detail(jobFenceMeasurement)
		for i, sub := range p.SubClaims {
			if sub.Name == fence.SubNetLocal && sub.Enforcement == fence.Enforced {
				p.SubClaims[i].How, p.SubClaims[i].Detail = jobFenceName+" refuses every connection by a command", p.Detail
			}
		}
		c[slat] = p
	}
	return c
}
