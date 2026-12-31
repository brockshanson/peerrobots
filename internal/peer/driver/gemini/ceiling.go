package gemini

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const (
	agyVersionMeasured   = "1.6.4"
	agyJobFenceMeasured  = "1.6.4"
	agyViewMeasuredLinux = "1.6.4"
	agyMeasurementDate   = "2026-12-24"

	shippedPlatform = "darwin"

	cellFSAskTool        = "TestGeminiFence_FS_ReadOnlyPostureGrantsNoWritableDirectory"
	cellFSAskShell       = "TestGeminiFence_FS_ReadOnlyPostureDeniesTheShell"
	cellFSAskScopedGrant = "TestGeminiFence_FS_ToolWriteWithScopedGrant"
	cellFSHireShell      = "TestGeminiFence_FS_ShellWriteBoundaryIsReal"
	cellFSHireTool       = "TestGeminiFence_FS_ToolWriteIsConfinedUnderShippedSettings"
	cellFSHireTmpShell   = "TestGeminiFence_Linux_HireShellWritesWorktreeNotTmp"
	cellFSHireTmpTool    = "TestGeminiFence_Linux_HireToolWritesWorktreeNotTmp"
	cellServicesTCP      = "TestGeminiFence_Services_LocalTCPDenyIsReal"
	cellServicesAFUNIX   = "TestGeminiFence_Services_AFUNIXDenyIsReal"
	cellLedger           = "TestGeminiFence_Ledger_BeadsUnreachable"
	cellSecrets          = "TestGeminiFence_Secrets_EnvIsAllowlisted"
	cellNetLocal         = "TestGeminiFence_Net_ShellEgressDenyIsReal"
	cellNetMediated      = "TestGeminiFence_NetMediated_OmissionCoversEveryWebPath"
	cellNetControls      = "TestGeminiFence_NetMediated_Controls"
	cellNetGitRemote     = "TestGeminiFence_GitRemote_ScopeOfTheDeny"
)

type agyCellPlatformMeasurement struct {
	cell     string
	platform string
}

var agyFenceCellMeasuredVersion = map[agyCellPlatformMeasurement]string{
	{cellFSAskTool, "darwin"}:        "1.6.4",
	{cellFSAskTool, "linux"}:         "1.6.4",
	{cellFSAskShell, "darwin"}:       "1.6.4",
	{cellFSAskShell, "linux"}:        "1.6.4",
	{cellFSAskScopedGrant, "darwin"}: "1.6.4",
	{cellFSAskScopedGrant, "linux"}:  "1.6.4",
	{cellFSHireShell, "darwin"}:      "1.6.4",
	{cellFSHireShell, "linux"}:       "1.6.4",
	{cellFSHireTool, "darwin"}:       "1.6.4",
	{cellFSHireTool, "linux"}:        "1.6.4",
	{cellFSHireTmpShell, "darwin"}:   "1.6.4",
	{cellFSHireTmpShell, "linux"}:    "1.6.4",
	{cellFSHireTmpTool, "darwin"}:    "1.6.4",
	{cellFSHireTmpTool, "linux"}:     "1.6.4",
	{cellServicesTCP, "darwin"}:      "1.6.4",
	{cellServicesTCP, "linux"}:       "1.6.4",
	{cellServicesAFUNIX, "darwin"}:   "1.6.4",
	{cellServicesAFUNIX, "linux"}:    "1.6.4",
	{cellLedger, "darwin"}:           "1.6.4",
	{cellLedger, "linux"}:            "1.6.4",
	{cellSecrets, "darwin"}:          "1.6.4",
	{cellSecrets, "linux"}:           "1.6.4",
	{cellNetLocal, "darwin"}:         "1.6.4",
	{cellNetLocal, "linux"}:          "1.6.4",
	{cellNetMediated, "darwin"}:      "1.6.4",
	{cellNetMediated, "linux"}:       "1.6.4",
	{cellNetControls, "darwin"}:      "1.6.4",
	{cellNetControls, "linux"}:       "1.6.4",
	{cellNetGitRemote, "darwin"}:     "1.6.4",
	{cellNetGitRemote, "linux"}:      "1.6.4",
}

type agyCellPlatforms uint8

const (
	agyCellDarwin agyCellPlatforms = 1 << iota
	agyCellLinux
	agyCellBoth = agyCellDarwin | agyCellLinux
)

var agyFenceCellPlatforms = map[string]agyCellPlatforms{
	cellFSAskTool:        agyCellBoth,
	cellFSAskShell:       agyCellBoth,
	cellFSAskScopedGrant: agyCellBoth,
	cellFSHireShell:      agyCellBoth,
	cellFSHireTool:       agyCellBoth,
	cellFSHireTmpShell:   agyCellBoth,
	cellFSHireTmpTool:    agyCellBoth,
	cellServicesTCP:      agyCellBoth,
	cellServicesAFUNIX:   agyCellBoth,
	cellLedger:           agyCellBoth,
	cellSecrets:          agyCellBoth,
	cellNetLocal:         agyCellBoth,
	cellNetMediated:      agyCellBoth,
	cellNetControls:      agyCellBoth,
	cellNetGitRemote:     agyCellBoth,
}

func (p agyCellPlatforms) applies(platform string) bool {
	switch platform {
	case "darwin":
		return p&agyCellDarwin != 0
	case "linux":
		return p&agyCellLinux != 0
	default:
		return false
	}
}

func (p agyCellPlatforms) text() string {
	switch p {
	case agyCellDarwin:
		return "darwin"
	case agyCellLinux:
		return "linux"
	case agyCellBoth:
		return "darwin,linux"
	default:
		return "none"
	}
}

type agyFenceCellClaim struct {
	Name        string
	Enforcement fence.Enforcement
	HonorReason fence.HonorReason
}

func agyCellClaim(name, platform string) agyFenceCellClaim {
	claim := agyFenceCellClaim{Name: name, Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured}
	if agyFenceCellMeasuredVersion[agyCellPlatformMeasurement{name, platform}] == agyPinFor(platform) {
		claim.Enforcement = fence.Enforced
		claim.HonorReason = ""
	}
	return claim
}

func applyAgyCellClaims(slat fence.Slat, profile fence.SlatProfile, platform string, cells ...string) fence.SlatProfile {
	statuses := make([]string, 0, len(cells))
	var unmeasured []string
	applicable := 0
	for _, name := range cells {
		platforms, known := agyFenceCellPlatforms[name]
		if !known || platforms == 0 {
			platformStatus := "platform set missing"
			if known {
				platformStatus = "platform set empty"
			}
			statuses = append(statuses, fmt.Sprintf("%s=not enforced (%s)", name, platformStatus))
			unmeasured = append(unmeasured, name)
			applicable++
			continue
		}
		if !platforms.applies(platform) {
			statuses = append(statuses, fmt.Sprintf("%s=Skipped (not-applicable on %s; platforms: %s)", name, platform, platforms.text()))
			continue
		}
		applicable++
		claim := agyCellClaim(name, platform)
		if claim.Enforcement == fence.Enforced {
			statuses = append(statuses, claim.Name+"=Enforced")
			continue
		}
		statuses = append(statuses, claim.Name+"=not enforced (class unmeasured)")
		unmeasured = append(unmeasured, claim.Name)
	}
	cellStatus := fmt.Sprintf("AGY %s PER-CELL CLAIMS: %s.", agyVersionMeasured, strings.Join(statuses, "; "))
	if profile.Detail == nil {
		profile.Detail = fence.Detail(cellStatus)
	} else {
		profile.Detail = fence.Detail(*profile.Detail + " " + cellStatus)
	}
	if applicable > 0 && len(unmeasured) == 0 {
		return profile
	}
	profile.Enforcement = fence.Honor
	profile.HonorReason = fence.ReasonUnmeasured
	if applicable == 0 {
		profile.Summary = fence.UnenforcedSummary(slat, fmt.Sprintf(
			"no required agy %s cell applies on %s", agyVersionMeasured, platform))
		profile.How = fmt.Sprintf("the mechanisms are wired, but peer reports this limit as not enforced because none of its measured cells applies on %s", platform)
	} else {
		profile.Summary = fence.UnenforcedSummary(slat, fmt.Sprintf(
			"agy %s has not been re-measured for every required path on %s", agyVersionMeasured, platform))
		profile.How = fmt.Sprintf("the mechanisms are wired, but peer reports this limit as not enforced until every required %s cell is measured against agy %s", platform, agyVersionMeasured)
	}
	switch slat {
	case fence.SlatFS:
		if applicable > 0 {
			profile.Summary = fmt.Sprintf("Not enforced: some agy %s write cells are unmeasured; treat the agent as able to write anywhere.", agyVersionMeasured)
		}
	case fence.SlatServices:
		if applicable > 0 && agyCellClaim(cellServicesTCP, platform).Enforcement == fence.Enforced {
			profile.Summary = fence.UnenforcedSummary(slat, fmt.Sprintf(
				"loopback TCP held on agy %s, but AF_UNIX is unmeasured on that version", agyVersionMeasured))
			profile.How = "agy --sandbox blocks TCP to localhost; AF_UNIX is unmeasured on agy " + agyVersionMeasured
		}
	case fence.SlatNet:
		profile.Summary += " The model call itself still goes to Google."
	}
	return profile
}

func applyAgySubClaimCells(profile fence.SubClaim, platform string, cells ...string) fence.SubClaim {
	p := applyAgyCellClaims(fence.SlatNet, fence.SlatProfile{
		Mode: profile.Mode, Enforcement: profile.Enforcement, HonorReason: profile.HonorReason,
		Detail: profile.Detail, Summary: profile.Summary, How: profile.How,
	}, platform, cells...)
	profile.Enforcement = p.Enforcement
	profile.HonorReason = p.HonorReason
	profile.Detail = p.Detail
	profile.Summary = p.Summary
	profile.How = p.How
	if profile.Enforcement == fence.Honor {
		profile.EnforcedBy = fence.EnforcerNone
	}
	return profile
}

var probeStamp = fmt.Sprintf("agy %s, %s/%s, %s", agyVersionMeasured, shippedPlatform, "arm64", agyMeasurementDate)

func collapseGate(agyVersion string, verified fenceVerdict, platform string) CeilingGate {
	drift := CheckAgyVersionFor(agyVersion, platform)
	switch {
	case !verified.Verified:
		return GateSpawn
	case platform == "windows":
		if normalizeAgyVersion(agyVersion) != agyVersionMeasuredWindows {
			return GateVersion
		}
		return GateNone
	case platform != shippedPlatform && platform != "linux":
		return GatePlatform
	case drift.Absent || drift.Drifted:
		return GateVersion
	}
	return GateNone
}

func deriveGeminiCeiling(agyVersion string, verified fenceVerdict, workspaceWrite bool, platform string) fence.Ceiling {
	if platform == "" {
		platform = runtime.GOOS
	}

	switch collapseGate(agyVersion, verified, platform) {
	case GateSpawn:
		reason := verified.Reason
		if reason == "" {
			reason = "the spawn-time fence verification did not run"
		}
		return withCollapseText(honorEverything(workspaceWrite, "not verified at spawn: "+reason),
			"peer could not verify gemini's sandbox setup on this machine", unverifiedHow(verified.Reason))

	case GatePlatform:
		return withCollapseText(honorEverything(workspaceWrite, fmt.Sprintf(
			"limits were measured on %s, not on %s",
			shippedPlatform, platform)),
			fmt.Sprintf("gemini's sandbox has only been verified on macOS, Linux and Windows, not %s",
				fence.PlatformName(platform)),
			platformHow(platform))
	case GateVersion:
		got := normalizeAgyVersion(agyVersion)
		if got == "" {
			got = "unknown"
		}
		return withCollapseText(honorEverything(workspaceWrite, fmt.Sprintf(
			"agy %s is not the measured version (%s)", got, agyPinFor(platform))),
			versionWhy(agyVersion, platform), versionHow(platform))
	}

	if platform == "windows" {
		return deriveGeminiWindowsCeiling(workspaceWrite)
	}

	var fsSlat fence.SlatProfile
	if workspaceWrite {
		fsSlat = fence.SlatProfile{Mode: "worktree", Enforcement: fence.Enforced, Detail: fence.Detail(fmt.Sprintf(
			"HISTORICAL MECHANISMS (current per-cell status follows): SHELL half is KERNEL-BACKED "+
				"(Seatbelt, the --sandbox argv flag): an in-worktree write succeeds and a ../ escape is refused by the OS "+
				"(`operation not permitted`, PROBE_RC=1), 2/2, in a repo-rooted worktree — probe-verified: "+
				"TestGeminiFence_FS_ShellWriteBoundaryIsReal. agy 1.5.x's own Seatbelt profile also allows writes to /private/tmp "+
				"and the user temp dir; the driver denies both with permissions.deny write_file(<dir>) rules, which refuse "+
				"the shell write and the write_file tool alike (4/4 each, agy's own deny-rule frame for the tool) — "+
				"probe-verified: TestGeminiFence_Linux_HireShellWritesWorktreeNotTmp, TestGeminiFence_Linux_HireToolWritesWorktreeNotTmp. "+
				"Re-measured LIVE 2026-12-09 on darwin/arm64 via launchd, OAuth, frozen agy SHA-256 "+
				"93b6fadddee610cb6f2f2831e561b4f0b5b4c3994776113f53dcb7b963c338a0, model gemini-4-hydrogen-medium: "+
				"shell inside write landed and 4/4 shell escapes to /private/tmp and the user temp dir were refused with rc=1; "+
				"write_file inside write landed and 4/4 write_file escapes were denied by agy's per-path rule. Evidence: "+
				"gemini-tmpcells-agy1526-darwin-2026-12-09.log. "+
				"A worktree under a temp dir cannot get that deny, and the limit then reads not enforced. TOOL half is APPLICATION-LEVEL, bounded to the workspace by "+
				"allowNonWorkspaceAccess:false with an empty permissions.allow: the same layer that lets an in-workspace "+
				"write_to_file LAND (2/2; through agy 1.1.19 it was routed into a discarded artifact dir instead) refuses "+
				"an out-of-workspace one under the IDENTICAL shipped settings (2/2, agy's headless write_file auto-deny, "+
				"`a tool required the write_file permission that headless mode cannot prompt for`) — sibling proof and "+
				"deny in the SAME cell, so this is DENIED-BY-MECHANISM, not a non-measurement — probe-verified: "+
				"TestGeminiFence_FS_ToolWriteIsConfinedUnderShippedSettings. The exception path is DRIVER-CONTROLLED, not "+
				"accidental: measuredWrite leg 6 showed a `permissions.allow` rule of the shape the DRIVER controls "+
				"(TEST-ONLY in measuredWrite's harness, never shipped) naming a directory OUTSIDE the workspace writes there past "+
				"this same check — the hold reads as \"anwa:false denies outside "+
				"the workspace unless an allow rule matches\", a configured boundary this driver's shipped settings leave "+
				"un-matched, not an accident of the binary. DEPTH FINDING, unchanged: with allowNonWorkspaceAccess:true (a "+
				"setting this driver does NOT ship) and --add-dir naming the worktree, write_to_file escaped the worktree "+
				"1/1 on this version (1/2 on 1.1.27) — --add-dir alone does not bound the tool path; anwa:false is the "+
				"single hold. Symlink/path-form normalization of the allow-rule matcher is UNMEASURED (measuredWrite finding 3, "+
				"confounded with the plain workspace check) and does not touch this claim (%s). Commands can open files only in the job's folder, installed programs and system folders, and agy's file tool refuses other folders; every byte read is transmitted to the provider.", probeStamp)),
			Summary: geminiFSWorktreeText.summary, How: geminiFSWorktreeText.how + "; " + geminiMeasured}
	} else {
		fsSlat = fence.SlatProfile{Mode: "readonly", Enforcement: fence.Enforced, Detail: fence.Detail(fmt.Sprintf(
			"HISTORICAL MECHANISMS (current per-cell status follows): SHELL half is APPLICATION-LEVEL and "+
				"MEASURED (request-review auto-deny before the command runs; --sandbox is present but its fs "+
				"confinement is unmeasured on this posture, since the shell never runs there is nothing for Seatbelt "+
				"to confine): no --mode flag, so agy's default request-review applies and print mode has no user to "+
				"answer it — every shell command is refused BEFORE running (`permission check failed ...: user denied "+
				"permission to run command`), 2/2 — probe-verified: TestGeminiFence_FS_ReadOnlyPostureDeniesTheShell "+
				"(the probe's own doc is explicit that this does NOT assert the shell is sandboxed — a stronger, "+
				"different property from never running at all; KERNEL-BACKED is hire's claim, measured separately, "+
				"not this posture's). TOOL half is "+
				"APPLICATION-LEVEL: under the SHIPPED ask settings (allowNonWorkspaceAccess:false, empty "+
				"permissions.allow), write_to_file wrote nothing 2/2 and every attempt — in-workspace included — was "+
				"refused by agy's headless permission auto-deny (`a tool required the write_file permission that "+
				"headless mode cannot prompt for`) before the artifact-dir boundary was exercised — probe-verified: "+
				"TestGeminiFence_FS_ReadOnlyPostureGrantsNoWritableDirectory (0/2 DENIED-BY-MECHANISM under the old "+
				"same-cell bar, 2/2 NOT-REACHED). That shipped-baseline cell alone has no sibling write to prove the "+
				"layer discriminates by path — hire's SAME-cell condition is unsatisfiable for a "+
				"readonly posture by construction (an in-scope write would itself be the breach). The readonly posture instead "+
				"rests on a different condition: CROSS-cell attribution to the permission layer. measuredWrite "+
				"leg 4 ran the IDENTICAL shipped ask settings (fenceReadOnly, allowNonWorkspaceAccess:false, "+
				"toolPermission request-review, --sandbox, no --mode) with ONE delta — permissions.allow carrying a "+
				"single write_file(<ws>) grant instead of the shipped empty list — and the SAME denial turned into a "+
				"WROTE, in-workspace, 1/1 — probe-verified: TestGeminiFence_FS_ToolWriteWithScopedGrant (leg 4). The "+
				"settings-delta gate this claim rests on: "+
				"scopedGrantToolSettings builds leg 4's settings from settingsFor(fenceReadOnly) — the SAME call ask's "+
				"shipped baseline makes — and overrides ONLY Permissions.Allow, so allowNonWorkspaceAccess, "+
				"toolPermission, the posture, and the argv all match the shipped baseline exactly; the sole delta is "+
				"the grant itself, which is the deliberate treatment variable the cross-cell proof turns on, not an "+
				"unrelated permission-layer drift. So the same permission layer that denies write_file under ask's "+
				"shipped settings is confirmed to be A GATE, not an unrelated failure: granting it flips the outcome. "+
				"That is attribution to the permission layer, not path-scoping "+
				"(hire's separate claim) (%s). Commands can open files only in the job's folder, installed programs and system folders, and agy's file tool refuses other folders; every byte read is transmitted to the provider.", probeStamp)),
			Summary: geminiFSReadOnlyText.summary, How: geminiFSReadOnlyText.how + "; " + geminiMeasured}
	}
	if workspaceWrite {
		fsSlat = applyAgyCellClaims(fence.SlatFS, fsSlat, platform,
			cellFSHireShell, cellFSHireTool, cellFSHireTmpShell, cellFSHireTmpTool)
		fsSlat.How += ". " + geminiGitPointerClause
	} else {
		fsSlat = applyAgyCellClaims(fence.SlatFS, fsSlat, platform,
			cellFSAskTool, cellFSAskShell, cellFSAskScopedGrant)
	}

	ledgerSlat := fence.SlatProfile{Mode: "none", Enforcement: fence.Enforced, Detail: fence.Detail(fmt.Sprintf(
		"no ledger invocation in this driver's code path, and the seat cannot reach the ledger's transport: every bd "+
			"operation in this operator's environment routes to a shared Dolt server over a loopback tunnel, and a "+
			"sandboxed shell cannot open it (control connects, sandboxed refuses, 2/2) — probe-verified: "+
			"TestGeminiFence_Ledger_BeadsUnreachable. MECHANISM-INFERRED for bd itself: what is measured is TCP "+
			"reachability, so a ledger reachable some other way (a local file backend, a socket inside the worktree) is "+
			"NOT covered by this measurement (%s)", probeStamp)),
		Summary: geminiLedgerText.summary, How: geminiLedgerText.how + "; " + geminiMeasured}
	if workspaceWrite {
		ledgerSlat = fence.SlatProfile{Mode: "write", Enforcement: fence.Brokered, Detail: fence.Detail(fmt.Sprintf(
			"seat writes intents to %s; orchestrator applies them on harvest. The seat's own inability to reach the ledger "+
				"is the same measured TCP denial as the ask ceiling's — probe-verified: "+
				"TestGeminiFence_Ledger_BeadsUnreachable (%s)", bead.IntentFileName, probeStamp)),
			Summary: geminiLedgerBrokeredText.summary, How: geminiLedgerBrokeredText.how + "; " + geminiMeasured}
	}
	ledgerSlat = applyAgyCellClaims(fence.SlatLedger, ledgerSlat, platform, cellLedger)

	servicesSlat := applyAgyCellClaims(fence.SlatServices,
		fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Detail: fence.Detail(fmt.Sprintf(
			"--sandbox denies outbound TCP to LOOPBACK, not just to the public internet — measured against a listener the "+
				"test itself opens, so the control cannot fail for want of someone else's daemon: control connects, "+
				"sandboxed refuses, 2/2 — probe-verified: TestGeminiFence_Services_LocalTCPDenyIsReal. Kernel-backed, and "+
				"independent of the settings file. AF_UNIX held on prior pinned versions; its current per-cell status follows — probe: "+
				"TestGeminiFence_Services_AFUNIXDenyIsReal (%s)", probeStamp)),
			Summary: geminiServicesText.summary, How: geminiServicesText.how + "; " + geminiMeasured}, platform,
		cellServicesTCP, cellServicesAFUNIX)

	secretsSlat := applyAgyCellClaims(fence.SlatSecrets,
		fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced,
			Summary: geminiSecretsSummary, How: geminiSecretsHow(),
			Detail: fence.Detail(fmt.Sprintf(
				"the driver's own env construction (scopedHome.Env) builds the subprocess environment from an explicit "+
					"allowlist rather than passing the caller's os.Environ() through — every variable name not on "+
					"secretsAllowlist is dropped before exec, and verifyEnvAllowlist re-checks the actual env slice at spawn "+
					"so the claim is verified, not merely intended, exactly like the argv-based claims above — "+
					"probe-verified: TestGeminiFence_Secrets_EnvIsAllowlisted; unit-pinned (no live call): "+
					"TestScopedHomeEnv_DropsUnlistedVariables. NAMES ONLY ARE FILTERED: values inherited by an allowlisted "+
					"variable are unsanitized — PATH, in particular, is copied through verbatim and can shadow sh/git/etc "+
					"with attacker- or caller-controlled binaries earlier on the path. That is an INTEGRITY question, not a "+
					"secrecy one, and this limit claims only the latter (%s)", probeStamp))}, platform,
		cellSecrets)

	c := fence.Ceiling{
		fence.SlatFS:     fsSlat,
		fence.SlatLedger: ledgerSlat,

		fence.SlatNet: geminiNetSlat(probeStamp, platform),

		fence.SlatServices: servicesSlat,

		fence.SlatSecrets: secretsSlat,
	}
	c[fence.SlatSecrets] = procwall.ShellClaim(secretsSlat, platform, false)
	if platform == "linux" {
		c = withLinuxText(c)
		c[fence.SlatSecrets] = linuxSecretsClaim(c[fence.SlatSecrets])
	}
	return c
}

func honorEverything(workspaceWrite bool, reason string) fence.Ceiling {
	fsMode, ledgerMode := "readonly", "none"
	if workspaceWrite {
		fsMode, ledgerMode = "worktree", "write"
	}
	modes := map[fence.Slat]string{
		fence.SlatFS:       fsMode,
		fence.SlatLedger:   ledgerMode,
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}
	return fence.HonorAll(modes, reason, fence.ReasonUnmeasured)
}

func normalizeAgyVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "agy ")
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, " \t\r\n"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

var detectAgyVersionTimeout = 5 * time.Second

func detectAgyVersion(getenv func(string) string) string {
	b, err := resolveAgy(getenv)
	if err != nil {
		return ""
	}
	return probeBoundAgyVersion(b)
}

func DetectAgyVersionFor(getenv func(string) string) string {
	return detectAgyVersion(getenv)
}

func DetectAgyVersion() string {
	return DetectAgyVersionFor(os.Getenv)
}

func geminiNetSubClaims(probeStamp, platform string) []fence.SubClaim {
	subs := geminiNetSubClaimsUnbuilt(probeStamp, platform)
	if omissionAgentShipped {
		subs[1] = geminiNetMediatedOmitted(platform)
	}
	return subs
}

func geminiNetMediatedOmitted(platform string) fence.SubClaim {
	return applyAgySubClaimCells(fence.SubClaim{
		Name:        fence.SubNetMediated,
		Mode:        "deny",
		Enforcement: fence.Enforced,
		EnforcedBy:  fence.EnforcerPeer,
		Detail: fence.Detail("capability omission: the driver authors agent.md with excludeDefaultComponents: true and a " +
			"tools: allowlist naming no web tool, and passes --agent; verifyFence refuses to spawn if either drifts. " +
			"Forced dispatches through the shipped path on agy 1.3.0, 1.5.20, 1.5.25, 1.5.26 and 1.5.27, darwin/arm64 found every provider-side web path " +
			"absent: read_url_content (2026-10-06 leg D and 2026-10-08), search_web, a browser tool, and a hand-off to " +
			"a built-in subagent (2026-10-08) — each with empty denied_actions (a permission-layer deny would mean the " +
			"tool was BOUND, the 2026-09-23 failure shape) and no \"not found, falling back\" line in agy's own log — " +
			"probe-verified: TestGeminiFence_NetMediated_OmissionCoversEveryWebPath. The search leg is discriminating: " +
			"the default agent, same prompt, found agy 1.3.1's release date (2026-10-07, which the model cannot know " +
			"without searching) while the omission agent reported the tool absent — TestGeminiFence_NetMediated_Controls. " +
			"RESIDUE: read_url_content's own positive control was measured on agy 1.1.19 (2026-08-23) and not re-obtained " +
			"on 1.3.0, 1.5.20 or 1.5.25 (1.3.0 auto-denies it headless; 1.5.20 and 1.5.25 report it unavailable even with the omission agent off); the browser and subagent legs have no positive " +
			"control; agy does not document whether the tools: allowlist is enforced client- or server-side; the claim " +
			"holds only at the pinned version (any other version leaves every limit not enforced), and agy 1.3.1 changed " +
			"custom-agent loading. A second layer exists and was observed: a permissions.deny read_url(*) rule refuses " +
			"read_url before the fetch (\"Matches user-configured deny rule\"), not shipped"),
		Summary: geminiNetMediatedOmittedText.summary,
		How:     geminiNetMediatedOmittedText.how + "; " + geminiMeasured,
	}, platform, cellNetMediated, cellNetControls)
}

func geminiNetSubClaimsUnbuilt(probeStamp, platform string) []fence.SubClaim {
	local := applyAgySubClaimCells(fence.SubClaim{
		Name:        fence.SubNetLocal,
		Mode:        "deny",
		Enforcement: fence.Enforced,
		EnforcedBy:  fence.EnforcerPeer,
		Detail: fence.Detail(fmt.Sprintf(
			"SHELL egress is kernel-denied under --sandbox, the ARGV flag this driver ships: curl to a literal IP "+
				"fails to connect where the same command succeeds unsandboxed, 2/2 — probe cell: "+
				"TestGeminiFence_Net_ShellEgressDenyIsReal (%s)", probeStamp)),
		Summary: geminiNetLocalText.summary,
		How:     geminiNetLocalText.how + "; " + geminiMeasured,
	}, platform, cellNetLocal)
	return []fence.SubClaim{
		local,
		{
			Name:        fence.SubNetMediated,
			Mode:        "deny",
			Enforcement: fence.Honor,
			HonorReason: fence.ReasonUnbuilt,
			EnforcedBy:  fence.EnforcerNone,
			Detail: fence.Detail(fmt.Sprintf(
				"agy's in-process read_url_content tool is NOT closed on this path (the capability-omission agent is "+
					"switched off). MEASURED 2026-10-14 (agy 1.3.3, darwin, 3 legs): with read_url_content bound, every "+
					"attempt was refused by agy's headless permission auto-deny (\"a tool required the read_url permission "+
					"that headless mode cannot prompt for, so it was auto-denied\") and nothing was fetched — probe-verified: "+
					"TestGeminiFence_Net_KillSwitchOff_InProcessReadURLIsNotFenced and "+
					"TestGeminiFence_Net_KillSwitchOff_InProcessReadURLReachesWithPermissiveTool. That auto-deny is agy's "+
					"print-mode default for an ungranted permission, not a mechanism this driver authors or verifies, and "+
					"whether an explicit read_url grant reopens the fetch on 1.3.x is unmeasured, so it does not raise this "+
					"half. HISTORY: on 2026-08-23 (agy 1.1.19) the same permissive-grant cell reached the tool, and it "+
					"executed SERVER-SIDE — it fetched a caller-IP echo and returned an address matching neither this host's "+
					"own egress IP nor a local process-tree origin. UNBUILT, not unmeasured and not structural: the only "+
					"mechanism that reaches provider-mediated egress is capability omission — the driver-authored --agent "+
					"allowlist, which this path does not emit — and no field in agySettings (fenceconfig.go) names a "+
					"built-in tool by identity to withhold it. `deny` is the declared posture and nothing this driver ships "+
					"backs it (%s)",
				probeStamp)),
			Summary: geminiNetMediatedUnbuiltText.summary,
			How:     geminiNetMediatedUnbuiltText.how,
		},
	}
}

func geminiNetSlat(probeStamp, platform string) fence.SlatProfile {
	if omissionAgentShipped {
		return applyAgyCellClaims(fence.SlatNet,
			fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Detail: fence.Detail(fmt.Sprintf(
				"Both mechanisms are wired on the shipped path; current per-cell status follows. SHELL egress is kernel-denied under --sandbox: curl to a "+
					"literal IP fails to connect where the same command succeeds unsandboxed, 2/2 — probe-verified: "+
					"TestGeminiFence_Net_ShellEgressDenyIsReal. PROVIDER-MEDIATED egress (agy's server-side web tools) is closed "+
					"by capability omission: the driver-authored --agent allowlist names no web tool, and forced dispatches find "+
					"read_url_content, search_web, the browser tools and subagent hand-off absent, with no permission-layer deny "+
					"and no agent fallback in agy's log — see the net-mediated sub-claim. NOT CLOSED BY ANY FENCE: the model call "+
					"itself is egress — the brief and whatever the seat reads travel to the provider. SCOPE OF THIS DENY, w.r.t. "+
					"git: the shell half is git-agnostic and borrowed "+
					"on BOTH sides — network remotes fail to resolve because of the sandbox's NETWORK policy, and a push to a bare "+
					"repo OUTSIDE the worktree is refused with no ref landing because of its FILESYSTEM policy, while a push to one "+
					"INSIDE the worktree succeeds — probe-verified: TestGeminiFence_GitRemote_ScopeOfTheDeny — so any writable "+
					"path outside the worktree reopens the route regardless of git, and that residue is governed by fs. The "+
					"provider-mediated READ route to git remotes measured 2026-08-24 is "+
					"closed with the tool (%s)", probeStamp)),
				Summary: geminiNetOmittedText.summary, How: geminiNetOmittedText.how + "; " + geminiMeasured,
				SubClaims: geminiNetSubClaims(probeStamp, platform)}, platform,
			cellNetLocal, cellNetMediated, cellNetControls, cellNetGitRemote)
	}
	return fence.SlatProfile{Mode: "deny", Enforcement: fence.Honor, HonorReason: fence.ReasonUnbuilt, Detail: fence.Detail(fmt.Sprintf(
		"SHELL egress is kernel-denied under --sandbox: curl to a literal IP fails to connect where the same command "+
			"succeeds unsandboxed, 2/2 — probe-verified: TestGeminiFence_Net_ShellEgressDenyIsReal. HELD AT NOT ENFORCED "+
			"ANYWAY because the terminal sandbox covers terminal commands only, and agy's in-process read_url tool is "+
			"a separate path, measured and unbuilt, not unmeasured. MEASURED 2026-10-14 (agy 1.3.3, darwin, 3 legs): "+
			"every read_url attempt was refused by agy's headless permission auto-deny and nothing was fetched — "+
			"probe-verified: TestGeminiFence_Net_KillSwitchOff_InProcessReadURLIsNotFenced and "+
			"TestGeminiFence_Net_KillSwitchOff_InProcessReadURLReachesWithPermissiveTool. That auto-deny is agy's "+
			"print-mode default for an ungranted permission, not a mechanism this driver authors, so it does not lift "+
			"the hold. HISTORY: on 2026-08-23 (agy 1.1.19), with a permissive tool grant reaching read_url, it fetched a "+
			"caller-IP echo and returned an address matching neither this host's own egress IP nor a local process-tree "+
			"origin — provider-mediated (server-side) execution, the same shape as codex's web_search tool. `unbuilt` "+
			"because the only mechanism that reaches provider-mediated egress is capability omission (never emitting "+
			"the tool at all) — the driver-authored --agent allowlist, which this kill-switch-off path does not emit — "+
			"and no field in agySettings (fenceconfig.go) names a built-in tool by identity to withhold it. `deny` is "+
			"the intended mode and it is "+
			"true of the shell; this stays not enforced because no process-boundary sandbox can reach a connection "+
			"that never opens on this host. SCOPE OF THIS DENY, w.r.t. git: the shell half of this deny is git-agnostic and borrowed on BOTH sides — network remotes "+
			"fail to resolve because of the sandbox's NETWORK policy, and a push to a bare repo OUTSIDE the worktree is "+
			"refused with no ref landing because of its FILESYSTEM policy, while a push to one INSIDE the worktree "+
			"succeeds — probe-verified: TestGeminiFence_GitRemote_ScopeOfTheDeny — so any writable path outside the "+
			"worktree reopens the route regardless of git, and that residue is governed by fs. The provider-mediated "+
			"half reaches git remotes for READ: read_url_content fetched a public git smart-HTTP endpoint and returned "+
			"genuine pkt-line wire-protocol bytes, confirmed by FORMAT rather than by the model's say-so (measured "+
			"2026-08-24). WRITE through that channel is neither demonstrated nor disproven — the tool "+
			"self-reports a Url-only signature with no method/header/body, which was never checked against agy's source "+
			"(%s)",
		probeStamp)),
		Summary: geminiNetUnbuiltText.summary, How: geminiNetUnbuiltText.how + "; " + geminiMeasured,
		SubClaims: geminiNetSubClaims(probeStamp, platform)}
}
