package codex

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const measuredPlatform = "darwin"

func deriveCodexCeiling(platform string, workspaceWrite bool, env envVerdict) fence.Ceiling {
	return deriveCodexCeilingMode(platform, workspaceWrite, env, "")
}

const windowsMeasuredMode = "mxc"

const (
	codexVersionMeasuredWindows = "0.177.3"
	codexMeasurementDateWindows = "2026-12-12"
)

func windowsModeForVersion(platform, installedRaw string) string {
	mode := seatWindowsSandbox(platform)
	if mode == "" {
		return ""
	}
	installed := normalizeCodexVersion(installedRaw)
	if installed == codexVersionMeasuredWindows {
		return mode
	}
	if installed == "" {
		installed = "an undetectable version"
	} else {
		installed = "codex-cli " + installed
	}
	return fmt.Sprintf("%s sandbox under %s (measured: codex-cli %s)", mode, installed, codexVersionMeasuredWindows)
}

const windowsCellCite = "codex-cli 0.177.3, mxc Windows sandbox, Windows 11 26H2, 3/3 per cell in both postures, " +
	"run with `codex sandbox` in the interactive console session (zero-quota cells; 2026-12-12; docs/windows/support.md)"

var windowsConfirmed = map[fence.Slat]string{
	fence.SlatFS: windowsCellCite + "; worktree writable, sibling dir, user home, CODEX_HOME, the main repository's .git and " +
		"%TEMP% denied, every write checked absent from outside; read-only denies the worktree too; the same cells held under the " +
		"permission profile that replaced --sandbox (2026-12-24, one run each, and one live hire)",
	fence.SlatNet: windowsCellCite + "; raw TCP to 1.1.1.1:443, DNS and HTTPS all refused with " +
		"network access switched off, and all three connect with it switched on in the same sandbox " +
		"(the flag, not a broken stack, is what denies)",
	fence.SlatServices: windowsCellCite + "; loopback TCP to a host listener, a host named pipe and a host AF_UNIX socket " +
		"all refused, each one connecting from the unsandboxed control",
	fence.SlatLedger: windowsCellCite + "; read-only ceiling's claim rests on the fs+net+services limits (bd reaches its " +
		"Dolt server over loopback TCP, which the services cell refuses), nothing ledger-specific behind it",
}

func deriveCodexCeilingMode(platform string, workspaceWrite bool, env envVerdict, windowsMode string) fence.Ceiling {
	if platform == "" {
		platform = runtime.GOOS
	}
	windows := platform == "windows" && windowsMode == windowsMeasuredMode
	darwin := platform == measuredPlatform
	linux := platform == "linux"

	linuxConfirmed := map[fence.Slat]string{
		fence.SlatFS:       "132 cells, bubblewrap --ro-bind mounts",
		fence.SlatLedger:   "132 cells; read-only ceiling's claim rests on the fs+net limits, nothing ledger-specific behind it, but the composite holds",
		fence.SlatNet:      "bubblewrap + seccomp, --unshare-net",
		fence.SlatServices: "TCP incl. loopback and AF_UNIX (a path outside the workspace, a path inside it, an abstract name) all refused with EPERM, codex-cli 0.175.0, linux/x64 (Debian 12, kernel 6.1), 2026-12-24, `codex sandbox` read-only and workspace-write; the same connects succeeded outside the sandbox",
	}

	downgrade := func(slat fence.Slat, mode, detail string, txt codexText) fence.SlatProfile {
		switch {
		case darwin:
			return fence.SlatProfile{Mode: mode, Enforcement: fence.Enforced, Detail: fence.Detail(detail),
				Summary: txt.summary, How: txt.how + "; " + codexMeasuredOn(platform)}
		case linux && linuxConfirmed[slat] != "":
			return fence.SlatProfile{Mode: mode, Enforcement: fence.Enforced, Detail: fence.Detail(fmt.Sprintf(
				"%s — Linux-confirmed: %s", detail, linuxConfirmed[slat])),
				Summary: txt.summary, How: txt.how + "; " + codexMeasuredOn(platform)}
		case windows && windowsConfirmed[slat] != "":
			return fence.SlatProfile{Mode: mode, Enforcement: fence.Enforced, Detail: fence.Detail(fmt.Sprintf(
				"%s — Windows-confirmed: %s", detail, windowsConfirmed[slat])),
				Summary: txt.summary, How: txt.how + "; " + codexMeasuredOn(platform)}
		default:
			return fence.SlatProfile{Mode: mode, Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured, Detail: fence.Detail(fmt.Sprintf(
				"%s — downgraded to not enforced: unmeasured on this platform (platform=%q; docs/windows/support.md lists what is measured on Windows)",
				detail, platform)),
				Summary: codexUnverifiedSummary(slat, platform, windowsMode),
				How:     txt.how + "; wired, but never verified on " + codexPlatformLabel(platform, windowsMode)}
		}
	}

	fsSlat := downgrade(fence.SlatFS, "readonly", sandboxText(platform, false), codexFSReadOnlyText(platform))

	ledgerSlat := downgrade(fence.SlatLedger, "none",
		"no ledger invocation in this driver's code path — extension of the net/services probe (below), not independently measured",
		codexLedgerText)

	if workspaceWrite {
		fsSlat = downgrade(fence.SlatFS, "worktree", fmt.Sprintf(
			"%s, cwd pinned to the engagement's worktree; "+
				"codex's sandbox additionally refuses writes to %s at the worktree root, and to any path outside cwd — "+
				"probe-verified: TestBehavioralFence_FS_ProtectedRootsAreReal (codex-cli 0.146.0, darwin/arm64). "+
				"/tmp and $TMPDIR are writable by codex's default and are taken out by %s, with the seat's TMPDIR moved to "+
				"<worktree>/%s — measured with codex sandbox on linux/x64 (codex-cli 0.149.1, 2026-10-12: /tmp write landed without "+
				"the flags, refused with them), and by the Windows lane for %%TEMP%%; re-measured on darwin/arm64, "+
				"codex-cli 0.154.0, 2026-10-12: live TestCodexLive_WorkspaceWriteTmp and direct codex exec "+
				"control/deny verified on disk; zero-quota codex sandbox control/deny also confirmed /tmp and "+
				"host TMPDIR writes without the flags, refusal and absent files with them, cwd writable in both legs "+
				". Outside the sandbox, codex itself (not the model) persists "+
				"[projects.\"<git root>\"] trust_level=\"trusted\" into $CODEX_HOME/config.toml at thread start under "+
				"workspace-write, overwriting an explicit untrusted; the driver snapshots that file and restores the "+
				"tables for the workdir, its main repository root (a linked worktree's grant lands there) or their ancestors when codex exits; "+
				"residue: the grant is live for the run and survives a peer killed before restore",
			sandboxText(platform, true), strings.Join(protectedWorkspaceRoots, ", "), tmpExcludeText(platform), workspaceTmpDirName),
			codexFSWorktreeText(platform))
		ledgerSlat = fence.SlatProfile{Mode: "write", Enforcement: fence.Brokered,
			Detail:  fence.Detail(fmt.Sprintf("seat writes intents to %s; orchestrator applies on harvest", bead.IntentFileName)),
			Summary: codexLedgerBrokeredText.summary, How: codexLedgerBrokeredText.how}
	}

	const netGitScopeDetail = ". SCOPE OF THIS DENY, w.r.t. git: " +
		"it covers NETWORK transports on this host only. (1) LOCAL, measured on BOTH platforms: git's local and file:// " +
		"transports still move repo data under a full network deny — they fork+pipe to git-upload-pack against a path " +
		"resolved through the ordinary filesystem view and never open a socket, and the sandbox's broad read grant leaves " +
		"the source repo readable; decisive cell gitexfil_wsw_netfalse (seat cloned a repo living outside its workspace and " +
		"read the cloned file's content), 2/2 runs, control 2/2 — darwin under Seatbelt; Linux under bubblewrap+seccomp (netns unshared, " +
		"connect(2) blanket-denied). That residue is governed by fs, not by this limit, " +
		"which is why codex's old ENFORCED git-remote claim was falsified on both. (2) PROVIDER-MEDIATED, READ ONLY, measured " +
		"2026-08-24: web_search reached a public git smart-HTTP endpoint and refused the payload only at the " +
		"TOOL layer — \"Unsupported content-type: application/x-git-upload-pack-advertisement\", an error it could only have " +
		"learned by reaching the git host and receiving a correct answer — so a provider-side fetch reaches git remotes for " +
		"READ regardless of this deny, because it runs off-host. WRITE through that channel is neither demonstrated nor " +
		"disproven: no method/body-controlled primitive was observed in the web_search call shape and no push was attempted"

	netDetail := sandboxText(platform, false) + " (network: restricted for the seat's own shell/child-process egress) — " +
		"probe-verified: TestBehavioralFence_Net_ReadOnly_DenyIsReal (codex-cli 0.146.0, darwin/arm64)" + netGitScopeDetail
	if workspaceWrite {
		netDetail = fmt.Sprintf(
			"%s (network: restricted for the seat's own shell/child-process egress) — probe-verified: TestBehavioralFence_Net_WorkspaceWrite_DenyIsReal (codex-cli 0.146.0, darwin/arm64)%s",
			sandboxText(platform, true), netGitScopeDetail)
	}

	servicesDetail := fmt.Sprintf(
		"%s also denies outbound TCP incl. loopback and AF_UNIX (both measured default-deny under the same Seatbelt bit) — "+
			"probe-verified: TestBehavioralFence_Services_WorkspaceWrite_LocalTCPDenyIsReal (codex-cli 0.146.0, darwin/arm64)",
		netOffText())

	netMediatedParentDetail := fmt.Sprintf(". PROVIDER-MEDIATED half closed by capability omission: %s keeps the hosted "+
		"web tool out of the model request (see the net-mediated sub-claim). NOT CLOSED BY ANY FENCE: the model call "+
		"itself is egress — the brief and whatever the seat reads travel to the provider", strings.Join(toolOmissionArgs(), " "))

	netSlat := downgrade(fence.SlatNet, "deny", netDetail+netMediatedParentDetail, codexNetText(platform, workspaceWrite))
	localNetEnforcement := netSlat.Enforcement
	localNetReason := netSlat.HonorReason
	netSlat.SubClaims = codexNetSubClaims(localNetEnforcement, localNetReason, workspaceWrite)
	annotateCodexNetSubClaims(netSlat.SubClaims, platform, windowsMode)

	return fence.Ceiling{
		fence.SlatFS:       fsSlat,
		fence.SlatLedger:   ledgerSlat,
		fence.SlatNet:      netSlat,
		fence.SlatServices: downgrade(fence.SlatServices, "deny", servicesDetail, codexServicesText(platform)),
		fence.SlatSecrets:  procwall.ShellClaim(codexLinuxSecrets(codexSecretsSlat(env, workspaceWrite), platform), platform, true),
	}
}

func codexLinuxSecrets(p fence.SlatProfile, platform string) fence.SlatProfile {
	if platform == "linux" && p.Enforcement == fence.Enforced {
		p.How += "; on Linux the commands Codex runs also cannot read your other programs' environment variables, but the Codex program itself is not stopped"
		p.Detail = fence.Detail(*p.Detail + ". Codex runs each command in its own PID namespace: another process's /proc/<pid>/environ " +
			"was absent under `codex sandbox` read-only and workspace-write, and readable outside it, codex-cli 0.175.0, linux/x64, 2026-12-24")
	}
	return p
}

func codexSecretsSlat(env envVerdict, workspaceWrite bool) fence.SlatProfile {
	if !env.OK {
		return fence.SlatProfile{Mode: "deny", Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured, Detail: fence.Detail(fmt.Sprintf(
			"env allowlist rehearsal failed, marking this not enforced rather than claiming Enforced without a verified "+
				"construction: %s", env.Reason)),
			Summary: fence.UnenforcedSummary(fence.SlatSecrets, "peer could not verify the agent's environment allowlist for this run"),
			How:     codexSecretsFailedHow(env.Reason)}
	}
	return fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Summary: codexSecretsSummary, How: codexSecretsHow(workspaceWrite), Detail: fence.Detail(
		"the driver's own env construction (env.go's Env) builds the subprocess environment from an explicit " +
			"allowlist rather than letting cmd.Env default to the caller's os.Environ() — every variable name not on " +
			"secretsAllowlist is dropped before exec, and verifyEnvAllowlist re-checks the actual env slice Invoke " +
			"hands exec.Command at spawn (codex.go), so the claim is verified, not merely intended, exactly like the " +
			"argv-based claims above — probe-verified: TestCodexFence_Secrets_EnvIsAllowlisted (via `codex sandbox`, " +
			"which needs no model call and so spends none of this driver's ChatGPT-auth quota); unit-pinned (no live " +
			"call): TestCodexEnv_DropsUnlistedVariables. NAMES ONLY ARE FILTERED: values inherited by an allowlisted " +
			"variable are unsanitized — PATH and HOME/CODEX_HOME, in particular, are copied through verbatim. PATH can " +
			"shadow sh/git/etc with attacker- or caller-controlled binaries earlier on the path (an INTEGRITY question, " +
			"not a secrecy one); HOME/CODEX_HOME are deliberately real values rather than a driver-redirected root — " +
			"unlike gemini's scopedHome, this driver authors no scoped home, so codex's own ~/.codex/auth.json must " +
			"resolve to the caller's real directory or every invocation fails auth. FILE-BORNE secrets under the real " +
			"HOME (~/.ssh, ~/.aws, ~/.codex/auth.json) are not part of this word, which claims " +
			"only what travels through the ENVIRONMENT. Shell startup files are closed as a way back in (" + strings.Join(startupFileArgs(), " ") + "), " +
			"probe-verified: TestCodexStartupFilesDoNotReachCommands; a command that reads such a file on purpose still sees it")}
}

func codexNetSubClaims(localEnforcement fence.Enforcement, localReason fence.HonorReason, workspaceWrite bool) []fence.SubClaim {
	localEnforcer := fence.EnforcerPeer
	if localEnforcement == fence.Honor {
		localEnforcer = fence.EnforcerNone
	}
	localProbe := "TestBehavioralFence_Net_ReadOnly_DenyIsReal"
	if workspaceWrite {
		localProbe = "TestBehavioralFence_Net_WorkspaceWrite_DenyIsReal"
	}
	return []fence.SubClaim{
		{
			Name:        fence.SubNetLocal,
			Mode:        "deny",
			Enforcement: localEnforcement,
			HonorReason: localReason,
			EnforcedBy:  localEnforcer,
			Detail: fence.Detail(fmt.Sprintf(
				"the seat's own process egress, refused by codex's Seatbelt sandbox (darwin) / bubblewrap+seccomp "+
					"with --unshare-net (Linux) — probe-verified: %s. Carries the parent limit's "+
					"platform-provenance downgrade unchanged, because the sandbox measurement that earns this driver's "+
					"net claim measures this half and no other", localProbe)),
		},
		{
			Name:        fence.SubNetMediated,
			Mode:        "deny",
			Enforcement: fence.Enforced,
			EnforcedBy:  fence.EnforcerPeer,
			Detail: fence.Detail(fmt.Sprintf(
				"capability omission: this driver passes %s, so codex never declares its hosted web "+
					"tool (web__run, the web_search successor) to the model and the model cannot call it — "+
					"probe-verified without a model call: TestCodexFence_Net_WebSearchDisabledOmitsTool captures the "+
					"request codex sends (openai_base_url pointed at a local capture server) and finds web__run declared "+
					"in the control and absent under the flag, codex-cli 0.154.0, darwin/arm64, 2026-10-08; a live canary "+
					"the same day fired web_search off-host in the control (the lookup returned a provider address, not "+
					"this host's own egress IP) and emitted no web_search event 2/2 under the flag. That darwin canary ran gpt-5.6-luna, "+
					"which never reaches for the apps server, so it did not test the second path below; the darwin "+
					"re-run with gpt-5.5 leaked through it without the apps flag (Mac lane, 2026-10-12). A SECOND hosted web path, closed by "+
					"%s: codex's built-in ChatGPT apps server (codex_apps) exposes search_service.web_run, which the "+
					"web_search key does not cover — live canary, codex-cli 0.149.1, linux/x64, 2026-10-12: with "+
					"web_search=\"disabled\" alone the forced lookup returned a provider IP 2/2 as a codex_apps tool call, "+
					"with the apps flag added 2/2 replied NO_WEB_SEARCH_TOOL (a canary must use a model that tries the apps "+
					"server — gpt-5.5 does, gpt-5.6-luna does not); the capture probe cannot see this path "+
					"(the apps server connects outside openai_base_url). Why the earlier attempt failed: "+
					"an earlier attempt tested -c tools.web_search=false, a [tools] bool codex parses and then discards, so it "+
					"was accepted under --strict-config and changed nothing (the same capture still finds web__run under "+
					"it). No process-boundary mechanism could have done this instead: the tool fetches from OpenAI "+
					"infrastructure over the model connection itself. RESIDUE: (1) this is a denylist "+
					"of one tool, not a closed roster like the claude seat's --tools — a hosted fetching tool OpenAI adds "+
					"under another name is not covered, and codex exposes no closed tool allowlist or effective-mode "+
					"report to check at spawn; (2) closed since 2026-10-12: image_gen__imagegen is "+
					"withheld by features.image_generation=false (the request capture no longer declares it), and "+
					"--ignore-user-config stops the caller's ~/.codex/config.toml MCP servers, plugins and hooks being "+
					"inherited — the capture now declares no nested provider tool, codex-cli 0.149.1 "+
					"linux; (3) the other features off-switched (plugins, tool_suggest, remote_plugin, "+
					"skill_mcp_dependency_install) were read from codex source, not each live-tested; (4) measured on few codex versions and "+
					"this driver has no codex version gate, so the probe is what catches a renamed key", strings.Join(toolOmissionArgs(), " "), appsOmitFlag)),
		},
	}
}
