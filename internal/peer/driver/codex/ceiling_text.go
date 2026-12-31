package codex

import (
	"fmt"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

type codexText struct{ summary, how string }

func sandboxText(platform string, workspaceWrite bool) string {
	return "codex exec " + strings.Join(append((&Driver{platform: platform}).profileArgs(workspaceWrite, nil), windowsSandboxArgs(platform)...), " ")
}

func netOffText() string {
	return "network={enabled=false}"
}

func tmpExcludeText(platform string) string {
	if platform == "windows" {
		return "moving %TEMP% and %TMP%"
	}
	return `":slash_tmp"="read" and moving $TMPDIR`
}

func codexFSReadOnlyText(platform string) codexText {
	return codexText{
		summary: "Enforced: the agent cannot write files.",
		how:     "codex runs it inside its read-only OS sandbox: " + sandboxText(platform, false),
	}
}

func codexFSWorktreeText(platform string) codexText {
	roots := make([]string, len(protectedWorkspaceRoots))
	for i, r := range protectedWorkspaceRoots {
		roots[i] = strings.TrimSuffix(r, "/")
	}
	return codexText{
		summary: "Enforced: the agent can write only inside its engagement worktree.",
		how: fmt.Sprintf("codex's OS sandbox refuses writes anywhere else; it can still read other files your account can read. %s with the working directory pinned to the worktree; %s "+
			"take /tmp and $TMPDIR out of the writable set and the agent's TMPDIR moves to <worktree>/%s; codex also "+
			"refuses writes to %s at the worktree root",
			sandboxText(platform, true), tmpExcludeText(platform), workspaceTmpDirName, strings.Join(roots, ", ")),
	}
}

var codexLedgerText = codexText{
	summary: "Enforced: the agent cannot reach the issue ledger; the sandbox that blocks its network also blocks the " +
		"ledger server's connection.",
	how: "peer's codex invocation makes no ledger call, and the sandbox's network deny refuses the TCP connection a " +
		"ledger client needs; inferred from the network measurement, not measured on its own",
}

var codexLedgerBrokeredText = codexText{
	summary: "Brokered: the agent cannot write the issue ledger itself; it leaves change requests in its worktree, and " +
		"peer applies them only when you harvest.",
	how: fmt.Sprintf("the agent writes intents to %s in its worktree; peer applies them on harvest, and the agent has no "+
		"ledger connection of its own", bead.IntentFileName),
}

func codexNetText(platform string, workspaceWrite bool) codexText {
	sandbox := sandboxText(platform, workspaceWrite)
	return codexText{
		summary: "Enforced: commands the agent runs cannot open network connections, and codex's hosted web and apps " +
			"tools are switched off; the model call itself still goes to OpenAI.",
		how: fmt.Sprintf("shell egress: %s (Seatbelt on macOS; bubblewrap and seccomp with a private network namespace "+
			"on Linux); hosted tools: %s keep web search, the apps server and image generation out of the model "+
			"request; git over a local file path is not network and is governed by fs", sandbox,
			strings.Join(toolOmissionArgs(), " ")),
	}
}

func codexServicesText(platform string) codexText {
	if platform == measuredPlatform {
		return codexText{
			summary: "Enforced: the agent cannot connect to services on this machine, including localhost ports and " +
				"Unix sockets.",
			how: "the sandbox's network deny (" + netOffText() + ") also refuses outbound TCP " +
				"to loopback and AF_UNIX sockets",
		}
	}
	if platform == "windows" {
		return codexText{
			summary: "Enforced: the agent cannot connect to services on this machine, including localhost TCP ports, " +
				"named pipes, and AF_UNIX sockets.",
			how: "codex's " + windowsMeasuredMode + " sandbox on Windows refuses outbound loopback TCP, host named pipes, " +
				"and AF_UNIX sockets from the agent's shell",
		}
	}
	return codexText{
		summary: "Enforced: the agent cannot connect to services on this machine, through localhost ports or Unix sockets.",
		how: "the sandbox's network deny (" + netOffText() + ") also refuses outbound TCP to " +
			"loopback and Unix socket connections",
	}
}

const codexSecretsSummary = "Enforced: the agent starts with only an allowlist of environment variables, so tokens " +
	"and keys in your shell environment are not passed to it."

func codexSecretsHow(workspaceWrite bool) string {
	cacheHandling := "GOCACHE and GOTMPDIR are dropped from the parent environment"
	if workspaceWrite {
		cacheHandling = "GOCACHE and GOTMPDIR are set to worktree paths by the driver"
	}
	return fmt.Sprintf("peer builds codex's environment from an explicit allowlist of variable names (%s, plus "+
		"variables the OS itself needs) and re-checks the exact environment at spawn; allowed values such as PATH "+
		"and HOME pass through unchanged, while %s; "+
		"verified without a model call", strings.Join(secretsAllowlist, ", "), cacheHandling)
}

func codexSecretsFailedHow(reason string) string {
	how := "peer builds codex's environment from an explicit allowlist and rehearses it before claiming anything; " +
		"that rehearsal failed on this machine"
	if reason != "" && fence.CheckUserText(reason, 0) == nil {
		how += ": " + reason
	}
	return how
}

func codexMeasuredOn(platform string) string {
	switch platform {
	case "darwin":
		return "measured on macOS arm64, last re-checked with codex-cli " + codexVersionMeasured
	case "linux":
		return "measured on Linux/x64 under bubblewrap, last re-checked with codex-cli 0.175.0 (2026-12-24)"
	case "windows":
		return "measured on Windows in codex's " + windowsMeasuredMode + " sandbox, which peer selects, with codex-cli " + codexVersionMeasuredWindows
	}
	return "measured on " + fence.PlatformName(platform)
}

func codexPlatformLabel(platform, windowsMode string) string {
	if platform == "windows" && windowsMode != "" && windowsMode != windowsMeasuredMode {
		if strings.Contains(windowsMode, " sandbox") {
			return "Windows in codex's " + windowsMode
		}
		return "Windows in codex's " + windowsMode + " sandbox"
	}
	return fence.PlatformName(platform)
}

func codexUnverifiedSummary(slat fence.Slat, platform, windowsMode string) string {
	label := codexPlatformLabel(platform, windowsMode)
	if len(label) > 50 {
		label = "Windows in codex's mxc sandbox with an unmeasured version"
	}
	return fence.UnenforcedSummary(slat, "codex's sandbox for this has not been verified on "+label)
}

func annotateCodexNetSubClaims(subs []fence.SubClaim, platform, windowsMode string) {
	for i := range subs {
		switch subs[i].Name {
		case fence.SubNetLocal:
			how := "codex's OS sandbox (Seatbelt on macOS; bubblewrap and seccomp with a private network namespace on Linux; the mxc sandbox on Windows)"
			if subs[i].Enforcement == fence.Honor {
				subs[i].Summary = codexUnverifiedSummary(fence.SlatNet, platform, windowsMode)
				subs[i].How = how + "; wired, but never verified on " + codexPlatformLabel(platform, windowsMode)
			} else {
				subs[i].Summary = "Enforced: commands the agent runs cannot open network connections."
				subs[i].How = how + "; " + codexMeasuredOn(platform)
			}
		case fence.SubNetMediated:
			subs[i].Summary = "Enforced: codex's hosted web search, apps and image tools are never offered to the model."
			subs[i].How = fmt.Sprintf("capability omission: %s; checked by capturing the request codex sends "+
				"(codex-cli 0.154.0 on macOS, codex-cli 0.149.1 on Linux); this is a list of known tools, so a hosted tool "+
				"codex adds under a new name is not covered", strings.Join(toolOmissionArgs(), " "))
		}
	}
}
