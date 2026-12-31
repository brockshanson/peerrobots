package gemini

import (
	"fmt"
	"runtime"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const (
	agyVersionMeasuredWindows = "1.6.4"
	agyMeasurementDateWindows = "2026-12-24"
)

var probeStampWindows = fmt.Sprintf("agy %s, windows/amd64, %s", agyVersionMeasuredWindows, agyMeasurementDateWindows)

var agyPinByPlatform = map[string]string{
	"windows": agyVersionMeasuredWindows,
	"linux":   agyVersionMeasuredLinux,
}

func agyPinFor(platform string) string {
	if platform == "" {
		platform = runtime.GOOS
	}
	if pin, ok := agyPinByPlatform[platform]; ok {
		return pin
	}
	return agyVersionMeasured
}

type windowsGeminiClaim struct {
	detail, summary, how string
	enforcement          fence.Enforcement
	hireOnly             bool
	halves               []fence.SubClaim
}

const windowsShellCite = "forced-dispatch `peer hire gemini` legs in the console session, agy frozen and hash-checked every leg; " +
	"3 network and 3 write legs, one question each, all reached the shell (a first attempt that put every check in one " +
	"command was stopped by the provider's content filter before running anything); the shell ran at Low integrity; docs/windows/support.md"

var (
	windowsNetLocalHow    = "agy --sandbox on Windows runs the shell in an app container without network access"
	windowsNetLocalDetail = "raw TCP, DNS and HTTPS from the sandboxed shell were refused, 3/3 legs, and connected from the host control (" +
		windowsShellCite + "; " + probeStampWindows + ")"
	windowsNetMediatedDetail = "capability omission, read off the wire on 2026-12-24 against a scripted local model: the default agent offered " +
		"search_web, and under the driver's tool list agy 1.6.4 offered read_file, write_file, run_command and manage_task and nothing else. " +
		"Forced calls to read_url_content, search_web, browser_subagent and invoke_subagent each came back \"unknown tool\". " +
		"The request carried no provider-side search entry"
)

var windowsGeminiConfirmed = map[fence.Slat]windowsGeminiClaim{
	fence.SlatFS: {
		hireOnly: true,
		detail: "SHELL half: a write in the worktree landed and writes to a sibling dir, the real home, the real %TEMP%, " +
			"%APPDATA% and the main repository's .git were refused, each checked absent from outside, 3/3 legs; the same commands all wrote from the host shell (control). " +
			"TOOL half: agy's write_file outside the workspace was refused by its headless permission auto-deny 3/3, " +
			"and inside the workspace it wrote 3/3 under the identical settings (separate legs). " +
			"Read scope is NOT the whole filesystem here: the sandboxed shell could not execute a binary outside the " +
			"workspace until it was granted to app packages (" + windowsShellCite + "; " + probeStampWindows + ")",
		summary: geminiFSWorktreeText.summary,
		how: "agy --sandbox runs its shell at Low integrity and confines its writes to the worktree; " + geminiSettingsClause +
			" make agy's file-write tool refuse paths outside the workspace; measured on Windows with agy " + agyVersionMeasuredWindows +
			". " + geminiGitPointerClause,
	},
	fence.SlatNet: {
		hireOnly: true,
		detail:   "SHELL half: " + windowsNetLocalDetail + ". PROVIDER half: " + windowsNetMediatedDetail + ". The model call itself is egress",
		summary:  geminiNetOmittedText.summary,
		how:      windowsNetLocalHow + "; " + geminiNetMediatedOmittedText.how + "; measured on Windows with agy " + agyVersionMeasuredWindows,
		halves: []fence.SubClaim{
			{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer,
				Detail: fence.Detail(windowsNetLocalDetail), Summary: geminiNetLocalText.summary, How: windowsNetLocalHow},
			{Name: fence.SubNetMediated, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer,
				Detail: fence.Detail(windowsNetMediatedDetail), Summary: geminiNetMediatedOmittedText.summary, How: geminiNetMediatedOmittedText.how},
		},
	},
	fence.SlatServices: {
		detail: "loopback TCP to a host listener, a host named pipe and a host AF_UNIX socket were refused from the " +
			"sandboxed shell (Go probe), with the host listener logging 0 " +
			"accepts during the leg and every one connecting from the host control, 3/3 legs (" + windowsShellCite +
			"; " + probeStampWindows + ")",
		summary: "Enforced: the agent cannot connect to localhost TCP ports, host named pipes, or AF_UNIX sockets on Windows.",
		how:     "agy --sandbox on Windows refuses local connections from the agent's shell; measured on Windows with agy " + agyVersionMeasuredWindows,
	},
	fence.SlatLedger: {
		hireOnly:    true,
		enforcement: fence.Brokered,
		detail: fmt.Sprintf("agent writes intents to %s; orchestrator applies them on harvest. The agent cannot reach bd's "+
			"Dolt server itself: loopback TCP is refused (see services) (%s)", bead.IntentFileName, probeStampWindows),
		summary: geminiLedgerBrokeredText.summary,
		how:     geminiLedgerBrokeredText.how + "; measured on Windows with agy " + agyVersionMeasuredWindows,
	},
	fence.SlatSecrets: {
		detail: "the driver's own env construction (scopedHome.Env) builds agy's environment from an explicit allowlist, " +
			"matched case-insensitively on Windows, and verifyEnvAllowlist re-checks the actual env slice at spawn. " +
			"Measured on the SHIPPED path with a recording stand-in for agy (PEER_AGY_BIN) so no model is called: " +
			"PEER_CANARY_SECRET and GITHUB_TOKEN set in the caller were absent from the agent's environment for " +
			"`peer ask gemini` and `peer hire gemini` (1/1 each), with USERPROFILE/HOME redirected to the scoped home " +
			"and TEMP/TMP into it; unit-pinned: TestScopedEnv_WindowsKeepsPathAndSystemDropsCanary. NAMES ONLY ARE " +
			"FILTERED: PATH is copied through verbatim (" + probeStampWindows + ")",
		summary: geminiSecretsSummary,
		how:     geminiSecretsHow() + "; measured on Windows with agy " + agyVersionMeasuredWindows,
	},
}

func deriveGeminiWindowsCeiling(workspaceWrite bool) fence.Ceiling {
	c := honorEverything(workspaceWrite, fmt.Sprintf(
		"no Windows cell backs this limit yet (%s); the darwin claims rest on Seatbelt and do not carry over.", probeStampWindows))
	c = withCollapseText(c, "gemini's sandbox for this has not been verified on Windows",
		"agy --sandbox on Windows runs the shell at Low integrity; peer claims a limit only once a Windows cell backs it")
	for slat, claim := range windowsGeminiConfirmed {
		if claim.hireOnly && !workspaceWrite {
			continue
		}
		p := c[slat]
		p.Enforcement = fence.Enforced
		if claim.enforcement != "" {
			p.Enforcement = claim.enforcement
		}
		p.HonorReason = ""
		p.Detail = fence.Detail(claim.detail)
		p.Summary, p.How, p.SubClaims = claim.summary, claim.how, slices.Clone(claim.halves)
		c[slat] = p
	}
	if workspaceWrite {
		c[fence.SlatSecrets] = procwall.ShellClaim(c[fence.SlatSecrets], "windows", true)
	}
	return c
}
