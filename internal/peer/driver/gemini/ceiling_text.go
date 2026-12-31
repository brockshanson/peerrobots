package gemini

import (
	"fmt"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

type geminiText struct{ summary, how string }

var geminiMeasured = fmt.Sprintf("measured on %s arm64 with agy %s (%s)",
	fence.PlatformName(shippedPlatform), agyVersionMeasured, agyMeasurementDate)

const geminiSettingsClause = "driver-authored agy settings in a scoped HOME (allowNonWorkspaceAccess:false, empty permissions.allow)"

const geminiGitPointerClause = "On macOS and native Windows, peer ships no outer wrapper that makes a linked-worktree .git pointer read-only; " +
	"the protection there is operator-side capture pinning, which ignores the lane pointer, pins the trusted admin directories, and disables hooks"

var geminiFSWorktreeText = geminiText{
	summary: "Enforced: the agent can write only inside its engagement worktree.",
	how: "its shell runs in an OS sandbox and its file tools refuse paths outside the workspace: agy --sandbox (Seatbelt) confines shell writes to the worktree, named with --add-dir; " + geminiSettingsClause +
		" make agy's file-write tool refuse any path outside the workspace",
}

var geminiFSReadOnlyText = geminiText{
	summary: "Enforced: the agent cannot write files.",
	how: "agy refuses every shell command and every file write in this mode: no --mode flag, so agy's request-review default applies and headless mode denies every shell command before " +
		"it runs; " + geminiSettingsClause + " deny every file-write tool call; --sandbox is passed as well; the ask agent also declares " +
		"no shell or file-write tool, so agy offers neither (both cells OMITTED at the measured agy)",
}

var geminiLedgerText = geminiText{
	summary: "Enforced: the agent cannot reach the issue ledger; its sandboxed shell cannot open the ledger server's connection.",
	how: "peer's agy invocation makes no ledger call, and agy --sandbox refuses the loopback TCP connection the ledger " +
		"server needs; a ledger reachable another way (a local file, a socket inside the worktree) is not covered",
}

var geminiLedgerBrokeredText = geminiText{
	summary: "Brokered: the agent cannot write the issue ledger itself; it leaves change requests in its worktree, and " +
		"peer applies them only when you harvest.",
	how: fmt.Sprintf("the agent writes intents to %s in its worktree; peer applies them on harvest, and agy --sandbox "+
		"refuses the ledger server's TCP connection", bead.IntentFileName),
}

var geminiServicesText = geminiText{
	summary: "Enforced: the agent cannot connect to localhost TCP ports or to Unix sockets (AF_UNIX) outside its worktree.",
	how:     "agy --sandbox (Seatbelt) refuses outbound TCP to loopback and connects to Unix sockets (AF_UNIX) outside the worktree; a socket inside the worktree is not covered",
}

const geminiSecretsSummary = "Enforced: the agent starts with only an allowlist of environment variables, so tokens " +
	"and keys in your shell environment are not passed to it."

func geminiSecretsHow() string {
	return fmt.Sprintf("peer builds agy's environment from an explicit allowlist of variable names (%s, plus variables "+
		"the OS itself needs) with HOME pointed at a driver-scoped directory, and re-checks the exact environment at "+
		"spawn; allowed values such as PATH pass through unchanged; %s",
		strings.Join(secretsAllowlist, ", "), geminiMeasured)
}

var geminiNetOmittedText = geminiText{
	summary: "Enforced: the agent's shell cannot open network connections and agy's web tools are withheld; the model " +
		"call itself still goes to Google.",
	how: "shell egress: agy --sandbox (Seatbelt) denies outbound connections; provider-side web tools: a driver-authored " +
		"custom agent (--agent, excludeDefaultComponents: true, a tools: allowlist naming no web tool), and peer refuses " +
		"to spawn if the agent file or flag drifts; git over a local path is not network and is governed by fs",
}

var geminiNetUnbuiltText = geminiText{
	summary: fence.UnenforcedSummary(fence.SlatNet, "the shell is network-sandboxed, but agy's built-in web tools are not withheld"),
	how: "shell egress: agy --sandbox (Seatbelt) denies outbound connections; provider-side web tools: nothing withholds " +
		"them on this path (the custom-agent allowlist is switched off), and agy's own headless permission default is " +
		"not a mechanism peer authors or verifies",
}

var geminiNetLocalText = geminiText{
	summary: "Enforced: commands the agent runs cannot open network connections.",
	how:     "agy --sandbox (Seatbelt) denies the shell's outbound connections",
}

var geminiNetMediatedOmittedText = geminiText{
	summary: "Enforced: agy's web search, URL fetch, browser and subagent tools are never offered to the model.",
	how: "capability omission: a driver-authored custom agent (excludeDefaultComponents: true, a tools: allowlist with " +
		"no web tool) passed with --agent; peer refuses to spawn if either drifts, and the claim holds only at the " +
		"verified agy version",
}

var geminiNetMediatedUnbuiltText = geminiText{
	summary: fence.UnenforcedSummary(fence.SlatNet, "agy's built-in web tools are not withheld on this path"),
	how: "no capability omission on this path; agy's headless permission default refused URL fetches when measured, " +
		"but peer neither authors nor verifies that default",
}

func withCollapseText(c fence.Ceiling, why, how string) fence.Ceiling {
	for slat, p := range c {
		p.Summary = fence.UnenforcedSummary(slat, why)
		p.How = how
		c[slat] = p
	}
	return c
}

func clean(s string) string {
	if fence.CheckUserText(s, 0) != nil {
		return ""
	}
	return s
}

func withReason(how, reason string) string {
	if r := clean(reason); r != "" {
		return how + ": " + r
	}
	return how
}

func unverifiedHow(reason string) string {
	return withReason("before claiming anything, peer rehearses agy's fence (scoped HOME and settings, --sandbox, the "+
		"custom agent, the environment allowlist) and that check failed", reason)
}

func platformHow(platform string) string {
	return fmt.Sprintf("the shell fence is agy --sandbox (Seatbelt on %s, user namespaces on %s, Low integrity on %s); what confines agy on %s has not been "+
		"measured, so peer claims nothing there. %s",
		fence.PlatformName(shippedPlatform), fence.PlatformName("linux"), fence.PlatformName("windows"),
		fence.PlatformName(platform), geminiGitPointerClause)
}

func versionWhy(installed, platform string) string {
	v := normalizeAgyVersion(installed)
	if v == "" {
		return "the installed agy version could not be determined"
	}
	return fmt.Sprintf("installed agy %s is not the version peer verified (%s)", v, agyPinFor(platform))
}

func versionHow(platform string) string {
	if platform == "linux" {
		linuxPin := agyPinFor("linux")
		return fmt.Sprintf("Linux was measured on Linux amd64 with agy %s (%s); peer claims nothing at any other version: install agy %s or treat the boundaries as unverified",
			linuxPin, agyMeasurementDateLinux, linuxPin)
	}
	measured := geminiMeasured
	if platform == "windows" {
		measured = "measured on Windows amd64 with agy " + agyVersionMeasuredWindows + " (" + agyMeasurementDateWindows + ")"
	}
	return fmt.Sprintf("agy's sandbox behaviour has changed between releases, so every claim is tied to the version it "+
		"was %s; with any other version peer claims nothing: install agy %s or treat the boundaries as unverified",
		measured, agyPinFor(platform))
}

func resolveFailedHow(err error) string {
	how := "peer resolves agy once (PEER_AGY_BIN, else PATH) and derives the fence from that exact binary; resolution failed"
	if err != nil {
		return withReason(how, err.Error())
	}
	return how
}

var geminiLinuxText = strings.NewReplacer(
	"agy --sandbox (Seatbelt)", "agy --sandbox (Linux user namespaces)",
	geminiMeasured, fmt.Sprintf("measured on Linux amd64 with agy %s (%s), cell by cell as the detail lists", agyVersionMeasuredLinux, agyMeasurementDateLinux),
)

func withLinuxText(c fence.Ceiling) fence.Ceiling {
	for slat, p := range c {
		p.Summary, p.How = geminiLinuxText.Replace(p.Summary), geminiLinuxText.Replace(p.How)
		for i, sub := range p.SubClaims {
			sub.Summary, sub.How = geminiLinuxText.Replace(sub.Summary), geminiLinuxText.Replace(sub.How)
			p.SubClaims[i] = sub
		}
		c[slat] = p
	}
	return c
}
