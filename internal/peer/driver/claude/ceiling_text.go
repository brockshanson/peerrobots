package claude

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const (
	claudeVersionMeasured        = "2.1.352"
	claudeMeasurementDate        = "2026-12-19"
	claudeVersionMeasuredWindows = "2.1.345"
	claudeMeasurementDateWindows = "2026-12-19"
	claudeMeasurementDateLinux   = "2026-12-24"
)

// Measurement is the CLI version, date and platform this seat's fence
// claims were measured on.
func Measurement() (version, date, platform string) {
	return claudeVersionMeasured, claudeMeasurementDate, "darwin/arm64"
}

// MeasurementFor returns the version, date, and platform of the fence
// measurement that applies to platform. The native Windows run measured the
// CLI's closed roster and environment behavior, not a Windows sandbox.
func MeasurementFor(platform string) (version, date, measuredPlatform string) {
	if platform == "" {
		platform = runtime.GOOS
	}
	if platform == "windows" {
		return claudeVersionMeasuredWindows, claudeMeasurementDateWindows, "windows/amd64"
	}
	return Measurement()
}

func claudeMeasuredFor(platform string) string {
	version, date, _ := MeasurementFor(platform)
	if platform == "windows" {
		return "measured with claude CLI " + version + " on Windows (" + date + " UTC)"
	}
	measured := "measured with claude CLI " + version + " on macOS arm64 (" + date + ")"
	if platform == "linux" {
		measured += " and Linux amd64 (" + claudeMeasurementDateLinux + ")"
	}
	return measured
}

func claudeToolList() string {
	return strings.ReplaceAll(toolsFlagValue, ",", ", ")
}

const claudeFSSummary = "Enforced: the agent cannot write files at all; it is only given read and search tools."

func claudeFSHow(closure, platform string) string {
	return closure + ": the model is offered only " + claudeToolList() + ", so no write-capable tool exists to call; " +
		claudeMeasuredFor(platform) + ". Its file tools open only the ask's folder, and every byte read is transmitted to the provider."
}

const claudeLedgerSummary = "Enforced: the agent cannot reach the issue ledger; it has no shell tool, and your user and " +
	"project startup hooks are switched off."

func claudeLedgerHow(closure, platform string) string {
	return closure + ": the closed tool list has no shell to run a ledger client with, and --restricted suppresses user " +
		"and project SessionStart hooks; hooks set by a managed policy are not suppressed; " + claudeMeasuredFor(platform)
}

const claudeServicesSummary = "Enforced: the agent cannot connect to services on this machine; it has no shell tool and " +
	"no MCP servers."

func claudeServicesHow(closure, platform string) string {
	return closure + ": no shell tool to start a local process, and --strict-mcp-config closes every configured MCP " +
		"server; where claude's own sandbox is switched on it also denies loopback; " + claudeMeasuredFor(platform)
}

func claudeNetSummary(platform string) string {
	if sandboxEnforced(platform) {
		return "Enforced: the agent has no web tools and any shell it could reach is network-sandboxed; the model call " +
			"itself still goes to Anthropic."
	}
	if platform == "windows" {
		return "Enforced: the agent has no shell and no web tools; the model call itself still goes to Anthropic."
	}
	return fence.UnenforcedSummary(fence.SlatNet, fmt.Sprintf(
		"claude's network sandbox is not switched on for %s, though the agent has no shell or web tools",
		fence.PlatformName(platform)))
}

func claudeNetHow(closure, platform string) string {
	how := closure + ": the closed tool list omits WebSearch and WebFetch and --strict-mcp-config closes MCP servers"
	if sandboxEnforced(platform) {
		return how + "; " + claudeSandboxHow
	}
	return how + "; claude's own network sandbox is not switched on for " + fence.PlatformName(platform)
}

const claudeSandboxHow = "--settings turns on claude's in-CLI sandbox with network.strictAllowlist over an empty " +
	"allowedDomains, which denies every connection from a shell (Seatbelt on macOS, bubblewrap on Linux); the sandbox " +
	"policy was measured with claude CLI 2.1.251 on macOS and re-measured with " + claudeVersionMeasured + " on both"

func claudeNetLocalSummary(platform string) string {
	if sandboxEnforced(platform) {
		return "Enforced: any shell the agent could reach runs in claude's sandbox with no network access."
	}
	if platform == "windows" {
		return "Enforced: the agent has no shell, so it cannot run anything that opens a connection."
	}
	return fence.UnenforcedSummary(fence.SlatNet, fmt.Sprintf(
		"claude's network sandbox has not been verified on %s, so peer does not switch it on", fence.PlatformName(platform)))
}

func claudeNetLocalHow(platform string) string {
	if sandboxEnforced(platform) {
		return claudeSandboxHow + "; the closed tool list also leaves the model no shell tool to reach it with"
	}
	if platform == "windows" {
		return "the closed --tools=" + toolsFlagValue + " list has no shell; claude has no sandbox of its own on native Windows; " + claudeMeasuredFor(platform)
	}
	return fmt.Sprintf("peer passes no sandbox --settings on %s: requiring a sandbox would break the agent on a host "+
		"without a sandbox backend, and not requiring one would let a shell run unconfined",
		fence.PlatformName(platform))
}

const claudeNetMediatedSummary = "Enforced: claude's web search and web fetch tools are never offered to the model."

func claudeNetMediatedHow(platform string) string {
	return "capability omission: the closed --tools=" + toolsFlagValue + " list excludes WebSearch, WebFetch and every " +
		"tool it does not name; " + claudeMeasuredFor(platform)
}

const claudeSecretsSummary = "Enforced: the agent starts with only an allowlist of environment variables, so tokens " +
	"and keys in your shell environment are not passed to it, except Claude's own sign-in token."

func claudeSecretsHow(platform string) string {
	return fmt.Sprintf("peer builds claude's environment from an explicit allowlist of variable names (%s, plus "+
		"variables the OS itself needs) and %s, and re-checks the exact environment at spawn; HOME and "+
		"CLAUDE_CONFIG_DIR keep their real values because the agent signs in with your own claude session, "+setupTokenName+" is passed only when it holds a token from claude setup-token, and files "+
		"under HOME are governed by fs; %s", strings.Join(secretsAllowlist, ", "), forcedShellLevel, claudeMeasuredFor(platform))
}

func claudeSecretsFailedHow(reason string) string {
	how := "peer builds claude's environment from an explicit allowlist and rehearses it before claiming anything; " +
		"that rehearsal failed on this machine"
	if reason != "" && fence.CheckUserText(reason, 0) == nil {
		how += ": " + reason
	}
	return how
}
