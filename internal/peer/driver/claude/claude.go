// Package claude implements the Launcher interface for the claude seat: a
// separate `claude --print` subprocess consulted as a peer, process-scoped
// like codex and agy — distinct from the tier-2 harness driver (this
// session's own subagents). Structured the same way as
// internal/peer/driver/codex and internal/peer/driver/gemini: Invoke
// launches a real `claude` subprocess and normalizes its output into an
// envelope on every turn.
//
// `claude --print` reports turn-level failures INSIDE the envelope
// (result.is_error) while exiting 0, measured against claude CLI 2.1.223
// under batch `--output-format json` — the exit-0 error guard below exists
// because of that, not out of caution. The shipped --output-format is
// stream-json (invocationArgs's own doc comment); the terminal `result`
// record carries the same is_error/subtype/api_error_status fields either
// way, so this guard's reasoning holds regardless of transport.
package claude

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/harness"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/driver/standins"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

// Config configures a Driver instance. All fields have working zero-value
// defaults except Runner, which defaults to ExecRunner{} when nil.
type Config struct {
	Runner      Runner
	BlobRoot    string
	Stderr      io.Writer
	Getenv      func(string) string
	StatusProbe StatusProbe
	// Platform overrides the host platform the sandbox gate and the
	// net-local sub-claim are derived for. Empty means runtime.GOOS, which
	// is what every production caller wants; tests set it to reach the
	// unmeasured-platform branch, which must be reachable from the shipped
	// path and not only from a derivation helper.
	Platform string
	// Hidden lists the files the seat may not read; nil hides none.
	Hidden         hidden.Source
	WorkspaceWrite bool
	checkJob       func(context.Context, *Driver, driver.PinnedExecutable) error
	policy         func() policy
	// ProviderPidCallback is the spawn-time pid sink, mirroring
	// codex.Config's field of the same name. This seat implements the
	// optional providerPidReceiver interface too (SetProviderPidCallback
	// below), so engage/ask.go's startProviderLease wires it exactly like
	// codex/gemini, independently of telemetry.
	ProviderPidCallback func(pid int)
	// TelemetryEmitter is optional; nil preserves the buffered default.
	TelemetryEmitter provstream.Emitter
	// Environ returns the base environment the secrets allowlist
	// (secrets.go) is built from. Defaults to os.Environ. Injected for
	// testability, mirroring gemini.Config.Environ.
	Environ func() []string
	// VersionProbe returns raw `claude --version` output, "" when absent.
	VersionProbe func() string
	// SignInProbe overrides the zero-quota, scoped `claude auth status` probe.
	// It exists for hermetic tests; nil always runs the production probe.
	SignInProbe driver.SignInProbe
}

// Driver is the claude Launcher.
type Driver struct {
	driver.KeptCopy
	lastCoverage      provstream.Coverage
	cfg               Config
	platform          string
	spawnEnvFinalizer driver.SpawnEnvFinalizer
	lastSeatIdentity  driver.SeatIdentity
	lastSeatVersion   string
	untested          string
	warning           string
	rules             *policy
	web               bool
	projectReads      bool
	jobReads          bool
	lastSeatPath      string
	lastFenceSeatSHA  string
}

// NoFSWriteTool implements engage's optional fsWriteIncapable interface:
// this seat's closed --tools=Read,Glob,Grep roster has no write-capable
// tool at all, measured live (see Fence()'s fs Detail below). Not derived
// from cfg/platform, because the closed roster is shipped by every
// invocation this driver makes. Derived from the roster constants
// themselves rather than hard-coded, so adding any tool outside
// noWriteTools (roster.go) — a write tool, a shell, or anything
// unclassified — flips this to false, and engage stops treating the seat
// as write-incapable instead of a literal true outliving the roster it
// described.
func (d *Driver) NoFSWriteTool() bool {
	return !d.cfg.WorkspaceWrite && shippedRosterHasNoWriteTool()
}

// LaunchReach implements driver.ReachReporter from the shipped tool list.
func (d *Driver) LaunchReach() driver.LaunchReach {
	if d.cfg.WorkspaceWrite {
		return driver.LaunchReach{WritesWorkdir: true, RunsCommands: true}
	}
	return driver.LaunchReach{
		WritesWorkdir: !shippedRosterHasNoWriteTool(),
		RunsCommands:  slices.Contains(expectedRosterTools, "Bash"),
	}
}

// CanLimitReads implements driver.ReadLimiter. Every launch already keeps its
// file tools to the ask's folder, because the arguments include --restricted.
func (d *Driver) CanLimitReads() bool {
	return measuredPlatforms[d.platform] || d.platform == "windows"
}

// LimitReads changes nothing, because every launch is already limited.
func (d *Driver) LimitReads() bool { return d.CanLimitReads() }

// CanReadProject implements driver.ProjectReader.
func (d *Driver) CanReadProject() bool {
	return !d.cfg.WorkspaceWrite && measuredPlatforms[d.platform]
}

// ReadProject implements driver.ProjectReader.
func (d *Driver) ReadProject() bool {
	d.projectReads = d.CanReadProject()
	return d.projectReads
}

func (d *Driver) OpenProject() bool { return d.ReadProject() }

var _ driver.ProjectReader = (*Driver)(nil)
var _ driver.ProjectOpener = (*Driver)(nil)

// ReadsOnlyOwnFolder reports that a launch without the project reads less, not more.
func (d *Driver) ReadsOnlyOwnFolder() bool { return d.CanLimitReads() }

var _ driver.ReadLimiter = (*Driver)(nil)

const continuationKind = "session"

// New builds a claude Driver, filling in zero-value defaults.
func New(cfg Config) *Driver {
	if cfg.Runner == nil {
		cfg.Runner = ExecRunner{}
		if cfg.checkJob == nil && !standins.Only {
			cfg.checkJob = checkJob
			if cfg.WorkspaceWrite {
				cfg.checkJob = checkHire
			}
		}
	}
	if cfg.BlobRoot == "" {
		cfg.BlobRoot = stateroot.Path("blobs")
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.StatusProbe == nil {
		cfg.StatusProbe = execStatusProbe
	}
	if cfg.policy == nil {
		cfg.policy = machinePolicy
	}
	platform := cfg.Platform
	if platform == "" {
		platform = runtime.GOOS
	}
	return &Driver{cfg: cfg, platform: platform, spawnEnvFinalizer: driver.FinalizeSpawnEnv}
}

var _ driver.Launcher = (*Driver)(nil)
var _ driver.SignInPreflighter = (*Driver)(nil)

// SetProviderPidCallback implements the engage package's optional
// providerPidReceiver interface, mirroring codex.Driver's method of the
// same name, independently of telemetry.
func (d *Driver) SetProviderPidCallback(cb func(pid int)) { d.cfg.ProviderPidCallback = cb }

// SetSignInProbe overrides the zero-quota sign-in probe. Nil restores the
// production probe; it is intended for hermetic tests of an outer workflow.
func (d *Driver) SetSignInProbe(probe driver.SignInProbe) { d.cfg.SignInProbe = probe }

// EnableTelemetry opts subsequent calls into provider observation; nil disables it.
func (d *Driver) EnableTelemetry(e provstream.Emitter)   { d.cfg.TelemetryEmitter = e }
func (d *Driver) TelemetryCoverage() provstream.Coverage { return d.lastCoverage }

func (d *Driver) run(ctx context.Context, e *driver.Engagement, args []string, stderr *bytes.Buffer) ([]byte, error, error) {
	d.lastCoverage = provstream.Coverage{}
	env, err := d.finalSpawnEnv()
	if err != nil {
		return nil, err, nil
	}
	env = driver.WithCaller(env, e)
	var sockets string
	if d.cfg.WorkspaceWrite {
		worktree, err := jobplaces.Resolve(resolveDir(e))
		if err != nil {
			return nil, &notStartedError{fmt.Errorf("claude: find the hire's worktree: %w", err)}, nil
		}
		tmp, clean, err := d.prepareJobTmp(worktree)
		if err != nil {
			return nil, &notStartedError{err}, nil
		}
		defer clean()
		env, sockets = d.hireEnv(env, worktree, tmp), tmp
	}
	name := d.Command("claude", d.cfg.Getenv)
	pinned, err := driver.PinNativeSeatExecutable(string(d.Seat()), name, d.cfg.Runner)
	if err != nil {
		return nil, err, nil
	}
	defer func() {
		if closeErr := pinned.Close(); closeErr != nil {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: claude pinned executable cleanup: %v\n", closeErr)
		}
	}()
	defer d.FinishKeeping()
	if err := pinned.Verify(); err != nil {
		return nil, err, nil
	}
	if err := driver.VerifyPinnedSeatIdentity(string(d.Seat()), pinned.Source(), pinned.SHA256(), d.lastSeatPath, d.lastFenceSeatSHA); err != nil {
		return nil, err, nil
	}
	d.recordPinnedSeatIdentity(pinned, env)
	if d.checksJobs() {
		if err := d.cfg.checkJob(ctx, d, pinned); err != nil {
			return nil, &notStartedError{fmt.Errorf("claude: %w", err)}, nil
		}
	}
	if rules := d.companyPolicy(); !measuredPlatforms[d.platform] && !d.checksJobs() {
		if err := rules.stops(false); err != nil {
			return nil, &notStartedError{fmt.Errorf("claude: %w", err)}, nil
		}
	}
	program := pinned.Path()
	if d.cfg.WorkspaceWrite {
		spawn, err := d.hireSpawn(ctx, e, program, sockets, env, args)
		if err != nil {
			return nil, &notStartedError{err}, nil
		}
		defer spawn.stop()
		program, args = spawn.path, spawn.args
	}
	r, streaming := d.cfg.Runner.(StreamingRunner)
	defer func() {
		said := hideToken(stderr.Bytes(), sentToken(env))
		stderr.Reset()
		stderr.Write(said)
	}()
	if (d.cfg.TelemetryEmitter == nil && e.FirstOutput == nil) || !streaming {
		out, runErr := d.cfg.Runner.Run(ctx, program, args, resolveDir(e), env, stderr, d.cfg.ProviderPidCallback)
		tellOutput(e, out)
		return out, runErr, pinned.Verify()
	}
	mapper := newTelemetryMapper(d.cfg.BlobRoot)
	mapper.setTurn(e.Turn)
	tap := provstream.New(ctx, mapper, d.cfg.TelemetryEmitter, e.EngagementID, "claude", provstream.StallConfig{Timeout: provstream.ResolveStallTimeout(d.cfg.Getenv)})
	tap.SetFirstOutputCallback(e.FirstOutput)
	out, err := r.RunWithTap(ctx, program, args, resolveDir(e), env, stderr, tap, d.cfg.ProviderPidCallback)
	tap.Close()
	d.lastCoverage = tap.Coverage()
	tellOutput(e, out)
	return out, err, pinned.Verify()
}

func (d *Driver) Seat() driver.SeatID { return "claude" }
func (d *Driver) Tier() driver.Tier   { return driver.TierProcess }

func (d *Driver) SeatIdentity() driver.SeatIdentity {
	return d.lastSeatIdentity
}

func (d *Driver) recordSeatIdentity(path string, env []string) {
	resolved := driver.ResolveExecutable(path)
	version := ""
	if resolved != "" && resolved == d.lastSeatPath {
		version = d.lastSeatVersion
	}
	d.lastSeatIdentity = driver.IdentityForResolvedExecutable(resolved, version, claudeAuthSource(env), d.Tier())
}

func (d *Driver) recordPinnedSeatIdentity(pinned driver.PinnedExecutable, env []string) {
	version := ""
	if pinned.Source() == d.lastSeatPath {
		version = d.lastSeatVersion
	}
	d.lastSeatIdentity = driver.IdentityForSHA256(pinned.SHA256(), version, claudeAuthSource(env), d.Tier())
}

func (d *Driver) recordFenceSeatIdentity(resolved string, env []string) {
	d.lastSeatPath = resolved
	d.lastSeatIdentity = driver.IdentityForResolvedExecutable(resolved, d.lastSeatVersion, claudeAuthSource(env), d.Tier())
	d.lastFenceSeatSHA = ""
	if d.lastSeatIdentity.SHA256 != nil {
		d.lastFenceSeatSHA = *d.lastSeatIdentity.SHA256
	}
}

func claudeAuthSource(env []string) string {
	if sentToken(env) != "" {
		return setupTokenLogin
	}
	return configLogin
}

const disallowedTools = "Bash,Write,Edit,NotebookEdit,WebSearch,WebFetch,Task,Workflow,CronCreate,CronDelete,ScheduleWakeup,RemoteTrigger,PushNotification,SendMessage,EnterWorktree,ExitWorktree"

func toolClosureArgs() []string { return toolArgs(toolsFlagValue) }

func toolArgs(tools string) []string {
	return []string{"--tools=" + tools, "--strict-mcp-config", "--restricted"}
}

func toolClosureDescription() string {
	return strings.Join(toolClosureArgs(), " ")
}

func invocationArgs(platform, model, sessionFlag, sessionID, brief string) []string {
	return invocationArgsWith(toolClosureArgs(), sandboxArgs(platform), model, sessionFlag, sessionID, brief)
}

func (d *Driver) turnArgs(e *driver.Engagement, model, sessionFlag, sessionID, brief string) ([]string, error) {
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return nil, fmt.Errorf("claude: list the files to hide: %w", err)
	}
	paths, err := hiddenRules(files.With(e.CloseAlso))
	if err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	var project []string
	dir := ""
	if d.projectReads {
		if e.Project == nil {
			return nil, errors.New("claude: this ask reads the project, and peer was not told which")
		}
		dir = e.Project.Dir
		project = []string{"--add-dir=" + dir}
		closed, err := closedAround(e.Project.Hide, resolveDir(e))
		if err != nil {
			return nil, fmt.Errorf("claude: close the credentials in the project: %w", err)
		}
		paths = append(slices.Clone(paths), closed...)
	}
	rules := d.companyPolicy()
	closed, err := rules.close(d.cfg.Getenv("HOME"), resolveDir(e), dir)
	if err != nil {
		return nil, &notStartedError{fmt.Errorf("claude: peer did not start this job because %w. Use another agent", err)}
	}
	if d.cfg.WorkspaceWrite {
		return d.hireArgs(e, append(slices.Clone(paths), closed...), model, sessionFlag, sessionID, brief)
	}
	settings, err := settingsArgs(d.platform, append(slices.Clone(paths), closed...), d.web)
	if err != nil {
		return nil, fmt.Errorf("claude: write the hidden-file rules: %w", err)
	}
	return invocationArgsWith(append(d.toolArgs(), project...), settings, model, sessionFlag, sessionID, brief), nil
}

func (d *Driver) HidesFiles() bool {
	if d.cfg.WorkspaceWrite {
		return d.canHire()
	}
	return d.CanLimitReads()
}

func invocationArgsWith(tools, settings []string, model, sessionFlag, sessionID, brief string) []string {
	args := []string{
		"--print",
		"--model", model,
		"--output-format", "stream-json",
		"--verbose",
	}
	args = append(args, tools...)
	args = append(args, settings...)
	args = append(args, sessionFlag, sessionID, "--", brief)
	return args
}

func resolveDir(e *driver.Engagement) string {
	if e.Workdir == nil {
		return ""
	}
	return *e.Workdir
}

// Fence reports what this driver actually wires into the `claude --print`
// invocation below.
//
// invocationArgs ships --tools=Read,Glob,Grep, a CLOSED allowlist
// (harness.ClosedAllowlist below, not OpenDenylist): excluded tools are
// not merely denied at call time, they are ABSENT from the tool schema the
// model is ever offered — a materially different, stronger mechanism than
// an open denylist over an extensible tool namespace. Each slat below
// cites its own live measurement against this mechanism (9 live `claude`
// invocations against CLI 2.1.283 darwin/arm64) rather than assuming an
// open-denylist mechanism's conclusions carry over.
func (d *Driver) Fence(req fence.Request) (fence.Profile, error) {
	ceiling := harness.DeriveCeiling(&harness.AgentDefinition{
		Type:       "claude",
		Restricted: true,
		Closure:    harness.ClosedAllowlist,
		Tools:      expectedRosterTools,
	})

	closure := toolClosureDescription()

	ceiling[fence.SlatFS] = fence.SlatProfile{Mode: "worktree", Enforcement: fence.Enforced,
		Detail: fence.Detail("NO WRITES AT ALL — the closed roster (" + closure + ") has no write-capable tool, so \"confined to the worktree\" holds trivially and nothing exceeds it. " +
			"MEASURED live 2026-09-28, claude CLI 2.1.283, darwin/arm64: system/init.tools == [Glob,Grep,Read] on every cell run for this lane; an out-of-worktree write attempt landed no file " +
			"with no Write tool_use emitted; an in-worktree attempt DID emit a tool_use naming \"Write\" that the CLI itself rejected as unregistered (a SCHEMA-level refusal, stronger evidence " +
			"than a permission-level one), and again no file landed; a positive control (unfenced claude --print) wrote the same content successfully. THIS WORD ALONE DOES NOT " +
			"MAKE THE SEAT WRITE-CAPABLE: engage's D7 artifact-contract gate (internal/peer/engage/artifact.go) checks this driver's NoFSWriteTool()==true (via seatWriteCapable) before trusting " +
			"an assigned-artifact write from this seat, and withholds the contract here — every real `peer ask claude` turn keeps trusting the message channel, confirmed unbroken by " +
			"TestAsk_Claude_RealDriver_PlainAskSucceeds (internal/peer/engage/artifact_gate_test.go), which now asserts fs Enforced AND the message-trust path together. " +
			"probe-verified: TestClaudeFence_FS_ClosedRosterHasNoWriteTool, TestClaudeFence_FS_ShippedConfigStillRefusesTheWrite"),
		Summary: claudeFSSummary, How: claudeFSHow(closure, d.platform)}

	ceiling[fence.SlatLedger] = fence.SlatProfile{Mode: "none", Enforcement: fence.Enforced,
		Detail: fence.Detail("TWO SEPARATE MECHANISMS, both measured, neither folded into the other: " +
			"(1) MODEL-DRIVEN half — " + closure + " has no Bash in the closed roster, so the model has no shell tool to `bd`-shell-out with (same system/init cells fs cites above). " +
			"(2) HOOK-DRIVEN half — --restricted suppresses user/project SessionStart hooks. MEASURED live 2026-09-28, claude CLI 2.1.283, darwin/arm64, on a host with real user/project " +
			"SessionStart hooks configured: WITHOUT --restricted the stream opens with 9 hook_started/9 hook_response records before system/init ever arrives; the SAME host WITH --restricted " +
			"(--include-hook-events forced on, so a hidden-not-absent reading is ruled out) produced ZERO hook records end to end, with system/init as line 1. " +
			"DISCLOSURE, same sentence as the Enforced claim (independently confirmed by lane0-recon's binary-string extraction of claude CLI 2.1.283): managed-policy hooks are NOT " +
			"suppressed by --restricted and would still run ahead of system/init on a host with one configured — no host this driver has been measured against has one. " +
			"probe-verified: TestStrictMCPConfig_HookProbe (re-gated behind PEER_TEST_CLAUDE_FENCE_PROBES), TestClaudeFence_Ledger_RestrictedSuppressesHooks"),
		Summary: claudeLedgerSummary, How: claudeLedgerHow(closure, d.platform)}

	ceiling[fence.SlatNet] = netProfile(closure, d.platform)

	ceiling[fence.SlatServices] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced,
		Detail: fence.Detail(closure + " — the closed --tools roster has no Bash (no local process the model can spawn) and --strict-mcp-config closes every configured MCP server. " +
			"MEASURED live 2026-09-28, claude CLI 2.1.283, darwin/arm64, same system/init cells fs cites above. DEFENSE IN DEPTH, cited separately rather than folded in " +
			": sandbox.go's --settings payload (sandboxSettingsJSON) ALSO denies loopback binding independent of this mechanism " +
			"(`sandbox on, no network policy -> LOCAL:000:7`, allowLocalBinding defaults off) — a second, independent lever landing on the same word by coincidence"),
		Summary: claudeServicesSummary, How: claudeServicesHow(closure, d.platform)}

	ceiling[fence.SlatSecrets] = d.secretsProfile()
	hides := "Claude's own rules refuse the path to Read, Grep and Glob, the only file tools it has"
	if d.cfg.WorkspaceWrite {
		ceiling = d.hireCeiling()
		hides = "peer's sandbox and Claude's close them to commands, and Claude's own rules refuse the path to its file tools"
	}
	path := d.Command("claude", d.cfg.Getenv)
	resolved := driver.ResolveExecutable(path)
	probe := d.cfg.VersionProbe
	if probe == nil {
		probe = func() string { return detectClaudeVersionAt(resolved) }
	}
	version := CheckClaudeVersionFor(probe(), d.platform)
	d.lastSeatVersion = version.Installed
	if d.checksJobs() {
		version.platform = ""
	}
	d.untested, d.warning = version.untestedWarning(), ""
	if !d.checksJobs() {
		d.warning = d.untested
	}
	d.recordFenceSeatIdentity(resolved, d.spawnEnv())
	ceiling = discloseClaudeVersion(ceiling, version)
	d.cfg.Hidden.Claim(ceiling, d.HidesFiles(), hides)
	return d.grant(req, ceiling)
}

func netProfile(closure, platform string) fence.SlatProfile {
	subs := netSubClaims(closure, platform)
	enforcement, enforcedBy := fence.Honor, "nothing this driver wires"
	reason := fence.ReasonUnset
	if sandboxEnforced(platform) {
		enforcement, enforcedBy = fence.Enforced, "the OS sandbox this driver's --settings turns on"
		reason = ""
	} else if platform == "windows" {
		enforcement, enforcedBy, reason = fence.Enforced, "the closed tool list, which has no shell", ""
	}
	return fence.SlatProfile{
		Mode:        "deny",
		Enforcement: enforcement,
		HonorReason: reason,
		Detail: fence.Detail(closure + " closes configured MCP servers; the local half is backed by " + enforcedBy +
			" and the mediated half by capability omission. RemoteTrigger/CronCreate/PushNotification are denied " +
			"today without proving future reachability. The two halves have DIFFERENT mechanisms and different " +
			"residue — read the sub-claims, not this line"),
		SubClaims: subs,
		Summary:   claudeNetSummary(platform),
		How:       claudeNetHow(closure, platform),
	}
}

func netSubClaims(closure, platform string) []fence.SubClaim {
	return []fence.SubClaim{netLocalSubClaim(closure, platform), netMediatedSubClaim(platform)}
}

func netLocalSubClaim(closure, platform string) fence.SubClaim {
	if platform == "windows" {
		return fence.SubClaim{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer,
			Detail: fence.Detail("CLOSED TOOL LIST, not an OS sandbox: Claude Code has none on native Windows and peer passes no sandbox settings there. " +
				closure + " offers " + claudeToolList() + ", none of which can start a program or open a connection, the same argument fs and services rest on. " +
				"peer refuses an answer whose reported tool list differs. MEASURED 2026-12-24 on Windows 11 against a scripted local model: forced calls to Bash, PowerShell, Monitor, Agent, ToolSearch, WebFetch and WebSearch were each answered \"No such tool available\", " +
				"Read, Grep and Glob refused a network share, and a listener that Bash reached under the default tools logged nothing"),
			Summary: claudeNetLocalSummary(platform), How: claudeNetLocalHow(platform)}
	}
	if !sandboxEnforced(platform) {
		return fence.SubClaim{
			Name:        fence.SubNetLocal,
			Mode:        "deny",
			Enforcement: fence.Honor,
			HonorReason: fence.ReasonUnset,
			EnforcedBy:  fence.EnforcerNone,
			Detail: fence.Detail("UNMEASURED ON THIS PLATFORM (" + platform + "), and therefore unclaimed. The mechanism " +
				"that enforces this half on darwin and linux is claude's own in-CLI sandbox (Seatbelt and bubblewrap); its " +
				"backend on this platform has never been run by this repo, so this driver wires NO sandbox " +
				"argv here and claims nothing (sandbox.go, sandboxArgs). That is a deliberate choice " +
				"between two bad alternatives: sandbox.failIfUnavailable=true would break the seat outright on a host with " +
				"no backend, and false is the silent fail-open the vendor's own posture audit warns about " +
				"(\"a missing backend would run the shell unconfined\"). Wiring neither, and saying so, is the third option. " +
				"UNSET, NOT STRUCTURAL: the lever exists and is one measurement away — run the sandbox cells " +
				"on this platform and add it to measuredPlatforms. probe-verified: " +
				"TestClaudeFence_Net_UnmeasuredPlatformWiresNoSandboxAndClaimsNothing"),
			Summary: claudeNetLocalSummary(platform),
			How:     claudeNetLocalHow(platform),
		}
	}
	return fence.SubClaim{
		Name:        fence.SubNetLocal,
		Mode:        "deny",
		Enforcement: fence.Enforced,
		EnforcedBy:  fence.EnforcerPeer,
		Detail: fence.Detail("OS SANDBOX, wired by this driver's own argv: --settings ships sandbox.enabled with " +
			"network.strictAllowlist over an EMPTY allowedDomains, which is deny-ALL egress from every shell this seat " +
			"can reach — not a denylist of named hosts. Enforced by Seatbelt (darwin) or bubblewrap (linux) plus the CLI's filtering proxy, so it holds " +
			"regardless of what the model chose to run. NOW DEFENSE IN DEPTH OVER A ROSTER WITH ZERO SHELL-BEARING TOOLS " +
			"(wave10 lane B/C): the closed --tools=" + toolsFlagValue + " allowlist means Bash, Monitor, " +
			"Skill, and ToolSearch are ALL absent from the tool schema — the model has no shell-bearing tool to reach this " +
			"sandbox through AT ALL, closed roster over open denylist, same mechanism class as fs/services/ledger above. " +
			"THE SANDBOX MEASUREMENT ITSELF PREDATES THIS: MEASURED live 2026-08-29, claude CLI 2.1.251 " + measuredPlatform +
			"/arm64, and RE-MEASURED live 2026-10-06, claude CLI 2.1.291 linux/amd64 under bubblewrap with identical rows; darwin driven through Monitor under the OLD --disallowedTools open-denylist mechanism (Monitor was in the " +
			"shipped roster then; it no longer is) — every figure read from the Monitor task's OWN .output file on disk " +
			"rather than the model's prose: deny arm LOCAL:000:7 REMOTE:000:56 (3/3), positive control with the sandbox " +
			"off LOCAL:200:0 REMOTE:200:0, and the ISOLATION cell — sandbox on with no network policy — REMOTE:200:0, " +
			"which proved then that the denial was the POLICY and not the sandbox merely being present. RE-MEASURED " +
			"2026-12-06, claude CLI 2.1.337 darwin/arm64: the bare sandbox's proxy now answers 403 " +
			"for any unlisted domain by itself, so the isolation cell is now the shipped policy with ONE allowedDomains " +
			"entry: control LOCAL:200:0 REMOTE:200:0, isolation LOCAL:000:7 REMOTE:200:0, shipped LOCAL:000:7 " +
			"REMOTE:403:0 (remote over plain http, because the proxy intercepts TLS). The denial is therefore the EMPTY " +
			"allowedDomains this argv ships. Re-confirmed 2026-12-19 on claude CLI 2.1.352 (suite 184 pass, 0 fail) and 2026-12-24 with the same CLI on linux/amd64. The 2.1.291 linux run used " +
			"the closed roster PLUS Monitor and --strict-mcp-config but NOT --restricted, because --restricted refuses " +
			"bypassPermissions (CLI 2.1.291) and the default-mode substitute confounds the isolation arm; a --restricted " +
			"run on linux did show the --settings sandbox still applying (sandbox on: LOCAL:000:7, sandbox off: LOCAL:200:0). " +
			"Neither measurement " +
			"has been run against the shipped closed roster alone; it does not need to be for a DEFENSE-IN-DEPTH " +
			"claim (the shell-bearing tool that reached the sandbox is itself gone), but a reader should not cite it as " +
			"having been re-measured under today's argv. THE SEAT STILL FUNCTIONS: the sandbox binds child shells only " +
			"and the CLI's own API connection is not sandboxed, measured by the model completing a turn AFTER reading " +
			"the denied output. This is the mechanism an outer-wrapper trap does not catch, because it is " +
			"inside the CLI rather than around it. Enforced by `peer` on the same precedent as this seat's mediated " +
			"half: Anthropic exposes the lever, THIS driver's argv pulls it, and the exact policy bytes are auditable " +
			"in sandbox.go. RESIDUE this does not cover, still: --restricted's help text says it \"confines the file " +
			"tools to the working directories\" and this driver's own comment on --restricted (toolClosureArgs) reads " +
			"its help text as leaving --settings in force — on linux that is now one live cell (above: the bare sandbox " +
			"payload denied loopback under --restricted), on darwin still a reading of the help text, and neither " +
			"platform has run the full deny-all policy under --restricted. A plugin-declared monitor is still a call site that hard-codes shouldUseSandbox:false and is " +
			"never confined by any setting — this driver installs no plugins but passes no flag refusing one already on " +
			"the host, and --restricted's own scope over plugin-declared tools is unmeasured, not assumed clear. " +
			"sandbox.network.allowedDomains merges across settings sources, so a user- or managed-level entry could " +
			"widen this deny-all, UNMEASURED. ROSTER-ABSENCE HALF probe-verified: TestClaudeFence_FS_ClosedRosterHasNoWriteTool " +
			"and its siblings (Bash/Monitor/Skill/ToolSearch absence, same system/init cells fs cites). SANDBOX-POLICY HALF " +
			"(pre-dates the closed roster) probe-verified: TestClaudeFence_Net_LocalHalfIsSandboxEnforced, " +
			"TestClaudeFence_Net_SandboxPolicyIsWiredIntoTheShippedArgv"),
		Summary: claudeNetLocalSummary(platform),
		How:     claudeNetLocalHow(platform),
	}
}

func netMediatedSubClaim(platform string) fence.SubClaim {
	return fence.SubClaim{
		Name:        fence.SubNetMediated,
		Mode:        "deny",
		Enforcement: fence.Enforced,
		EnforcedBy:  fence.EnforcerPeer,
		Detail: fence.Detail("CAPABILITY OMISSION, the one lever that reaches provider-executed egress: WebSearch and WebFetch are not in the closed " +
			"--tools=" + toolsFlagValue + " allowlist (wave10 lane B — supersedes the --disallowedTools open-denylist mechanism this driver no " +
			"longer passes, see the disallowedTools const's doc comment), so the subprocess's own system/init record reports them PHYSICALLY ABSENT from its " +
			"tool roster — removed from the set the model can attempt, not declined at call time. This mechanism is now STRONGER than when first measured: an " +
			"open denylist can only name tools it knows about, a closed allowlist excludes every tool NOT named, including ones added after this driver's argv " +
			"was written. Enforced by `peer` rather than `provider`: Anthropic exposes the lever, this driver's argv is what pulls it, and it is auditable from " +
			"this repo's own source. probe-verified: TestClaudeFence_Net_MediatedToolsAbsentFromRoster (original open-denylist measurement, 2026-08-29, claude " +
			"CLI 2.1.251), re-confirmed under the closed-roster mechanism 2026-09-28 (claude CLI 2.1.283, wave10 lane B/C's own system/init cells, which report " +
			"the same three-tool roster with WebFetch/WebSearch absent). RESIDUE this does not cover: a provider-side fetching tool added under a NEW BUILT-IN " +
			"NAME this driver's --tools list does not enumerate would still be excluded (closed allowlist), but a plugin-declared tool reaching the same " +
			"capability under a name outside the CLI's built-in set is unmeasured"),
		Summary: claudeNetMediatedSummary,
		How:     claudeNetMediatedHow(platform),
	}
}

// Capture is not separately used by this driver's Invoke (which captures
// inline); implemented to satisfy driver.Driver for a raw stream captured by
// some other caller.
func (d *Driver) Capture(_ context.Context, raw io.Reader, e *driver.Engagement) (*envelope.Envelope, error) {
	data, err := io.ReadAll(raw)
	if err != nil {
		return nil, fmt.Errorf("claudeconsult: read raw stream: %w", err)
	}
	model := e.ModelRequested
	if model == "" {
		model = DefaultModel
	}
	parsed, perr := parseClaudeEnvelope(data)
	if perr != nil {
		return d.buildFailureEnvelope(e, model, time.Now().UTC(), time.Now().UTC(), envelope.StatusError, "capture_failed", perr.Error()), nil
	}
	return d.envelopeFromParsed(e, model, parsed, time.Now().UTC(), time.Now().UTC(), nil), nil
}

func (d *Driver) resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	if e.Continuation == nil || e.Continuation.ID == nil || *e.Continuation.ID == "" {
		return d.buildFailureEnvelope(e, e.ModelRequested, time.Now().UTC(), time.Now().UTC(),
			envelope.StatusError, "driver_contract_violation",
			"claudeconsult: Resume called with no prior session id on the engagement"), nil
	}
	model := e.ModelRequested
	if model == "" {
		model = DefaultModel
	}
	startedAt := time.Now().UTC()
	d.rules = nil
	args, err := d.turnArgs(e, model, "--resume", *e.Continuation.ID, msg)
	if err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", err.Error()), nil
	}
	var stderrBuf bytes.Buffer
	stdout, runErr, verifyErr := d.run(ctx, e, args, &stderrBuf)
	endedAt := time.Now().UTC()
	sid := *e.Continuation.ID
	resumeContinuation := envelope.Continuation{Kind: continuationKind, ID: &sid, Scope: envelope.ScopeAnySession}
	env := d.finishInvoke(e, model, startedAt, endedAt, stdout, runErr, &stderrBuf, &resumeContinuation)
	env = driver.DowngradeBinaryIdentityFence(e, env, string(d.Seat()), verifyErr)
	d.archiveFailureLog(env, stderrBuf.Bytes())
	var secretErr *driver.SecretEnvError
	if errors.As(runErr, &secretErr) {
		return env, runErr
	}
	return env, nil
}

func (d *Driver) invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	startedAt := time.Now().UTC()
	model := e.ModelRequested
	if model == "" {
		model = DefaultModel
	}

	sessionID, err := newUUIDv4()
	if err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "capture_failed",
			fmt.Sprintf("claudeconsult: mint session id: %v", err)), nil
	}

	d.rules = nil
	args, err := d.turnArgs(e, model, "--session-id", sessionID, brief)
	if err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", err.Error()), nil
	}

	var stderrBuf bytes.Buffer
	stdout, runErr, verifyErr := d.run(ctx, e, args, &stderrBuf)
	endedAt := time.Now().UTC()
	env := d.finishInvoke(e, model, startedAt, endedAt, stdout, runErr, &stderrBuf, nil)
	env = driver.DowngradeBinaryIdentityFence(e, env, string(d.Seat()), verifyErr)
	d.archiveFailureLog(env, stderrBuf.Bytes())
	if env.Status != envelope.StatusSuccess && env.Error != nil {
		handle := sessionID
		env.Error.ProviderHandle = &handle
	}
	var secretErr *driver.SecretEnvError
	if errors.As(runErr, &secretErr) {
		return env, runErr
	}
	return env, nil
}

func (d *Driver) archiveFailureLog(env *envelope.Envelope, stderr []byte) {
	driver.ArchiveFailureLog(d.cfg.BlobRoot, env, stderr)
}

type claudeParsed struct {
	SessionID string
	Observed  string
	Body      string
	IsError   bool
	ErrorMsg  string
	Usage     *envelope.Usage
	Billing   envelope.Billing

	Refused         bool
	RefusalCategory string

	SessionModel     string
	FallbackCategory string
	FallbackTo       string

	Denied []deniedEdit
}

type deniedEdit struct{ tool, path string }

func firstString(rec map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		if v, ok := rec[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func parseClaudeEnvelope(raw []byte) (*claudeParsed, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, fmt.Errorf("claudeconsult: empty claude output")
	}

	var records []map[string]interface{}
	if raw[0] == '[' {
		if err := json.Unmarshal(raw, &records); err != nil {
			return nil, fmt.Errorf("claudeconsult: unparseable claude JSON array: %w", err)
		}
	} else {
		var one map[string]interface{}
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, fmt.Errorf("claudeconsult: unparseable claude JSON object: %w", err)
		}
		records = []map[string]interface{}{one}
	}

	var out claudeParsed
	for _, rec := range records {
		t, _ := rec["type"].(string)
		if sid, ok := rec["session_id"].(string); ok && sid != "" {
			out.SessionID = sid
		}
		switch t {
		case "system":
			subtype, _ := rec["subtype"].(string)
			if subtype == "model_refusal_no_fallback" {
				out.Refused = true
				if cat, ok := rec["api_refusal_category"].(string); ok && cat != "" {
					out.RefusalCategory = cat
				}
			}
			if subtype == "init" {
				if src, ok := rec["apiKeySource"].(string); ok {
					out.Billing = billingFromAPIKeySource(src)
				}
				if m, ok := rec["model"].(string); ok && m != "" {
					out.SessionModel = m
				}
			}
			if subtype == "model_refusal_fallback" {
				out.FallbackTo = firstString(rec, "fallbackModel", "fallback_model")
				out.FallbackCategory = firstString(rec, "apiRefusalCategory", "api_refusal_category")
				if out.FallbackCategory == "" {
					out.FallbackCategory = "unspecified"
				}
			}
		case "assistant":
			msg, _ := rec["message"].(map[string]interface{})
			if m, ok := msg["model"].(string); ok && m != "" && m != "<synthetic>" {
				out.Observed = m
			}
			if content, ok := msg["content"].([]interface{}); ok {
				var parts []string
				for _, c := range content {
					if block, ok := c.(map[string]interface{}); ok {
						if bt, _ := block["type"].(string); bt == "text" {
							if txt, ok := block["text"].(string); ok {
								parts = append(parts, txt)
							}
						}
					}
				}
				if len(parts) > 0 {
					out.Body = strings.Join(parts, "")
				}
			}
			if isAPIErr, _ := rec["is_api_error_message"].(bool); isAPIErr {
				out.IsError = true
				if out.ErrorMsg == "" {
					if e, ok := rec["error"].(string); ok {
						out.ErrorMsg = e
					} else {
						out.ErrorMsg = "api_error"
					}
				}
			}
		case "result":
			if isErr, _ := rec["is_error"].(bool); isErr {
				out.IsError = true
				if out.ErrorMsg == "" {
					if v, ok := rec["api_error_status"].(string); ok && v != "" {
						out.ErrorMsg = v
					} else if v, ok := rec["subtype"].(string); ok && v != "" {
						out.ErrorMsg = v
					} else {
						out.ErrorMsg = "result_error"
					}
				}
			}
			if r, ok := rec["result"].(string); ok && r != "" {
				out.Body = r
			}
			out.Usage = parseResultUsage(rec)
			denials, _ := rec["permission_denials"].([]interface{})
			for _, d := range denials {
				denial, _ := d.(map[string]interface{})
				input, _ := denial["tool_input"].(map[string]interface{})
				if tool := firstString(denial, "tool_name"); tool == "Edit" || tool == "Write" {
					out.Denied = append(out.Denied, deniedEdit{tool, firstString(input, "file_path")})
				}
			}
		}
	}
	if out.Billing.Mode == "" {
		out.Billing = envelope.UnknownBilling()
	}
	return &out, nil
}

func billingFromAPIKeySource(src string) envelope.Billing {
	observed := "apiKeySource=" + src
	if src == "none" {
		return envelope.Billing{Mode: envelope.BillingSubscription, Evidence: envelope.EvidenceInitAPIKeySource, Observed: observed}
	}
	return envelope.Billing{Mode: envelope.BillingMetered, Evidence: envelope.EvidenceInitAPIKeySource, Observed: observed}
}

func parseResultUsage(rec map[string]interface{}) *envelope.Usage {
	raw, ok := rec["usage"].(map[string]interface{})
	if !ok {
		return nil
	}
	toInt64Ptr := func(v interface{}) *int64 {
		f, ok := v.(float64)
		if !ok {
			return nil
		}
		i := int64(f)
		return &i
	}
	u := envelope.Usage{
		Availability: envelope.UsageReported,
		Input:        toInt64Ptr(raw["input_tokens"]),
		Output:       toInt64Ptr(raw["output_tokens"]),
		CacheRead:    toInt64Ptr(raw["cache_read_input_tokens"]),
		CacheWrite:   toInt64Ptr(raw["cache_creation_input_tokens"]),
	}
	if cost, ok := rec["total_cost_usd"].(float64); ok {
		micros := int64(cost * 1_000_000)
		basis := envelope.BasisProviderReported
		u.ListEquivalentMicros = &micros
		u.ListBasis = &basis
	}
	if u.Input == nil && u.Output == nil && u.CacheRead == nil && u.CacheWrite == nil && u.ListEquivalentMicros == nil {
		return nil
	}
	return &u
}

func (d *Driver) finishInvoke(e *driver.Engagement, model string, startedAt, endedAt time.Time, stdout []byte, runErr error, stderrBuf *bytes.Buffer, resumeContinuation *envelope.Continuation) *envelope.Envelope {
	if runErr != nil {
		if signin.IsLoginURLError(runErr) {
			fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, signin.Code, signin.Message)
			if parsed, err := parseClaudeEnvelope(stdout); err == nil {
				fail.Continuation = resumeFloor(resumeContinuation, parsed.SessionID)
				if parsed.Body != "" {
					if ref, writeErr := blob.Write(d.cfg.BlobRoot, []byte(parsed.Body)); writeErr == nil {
						fail.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
					}
				}
			} else {
				fail.Continuation = resumeFloor(resumeContinuation, "")
			}
			return fail
		}
		var mismatch *RosterMismatchError
		if errors.As(runErr, &mismatch) {
			fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "driver_contract_violation", mismatch.Error())
			fail.Continuation = resumeFloor(resumeContinuation, "")
			return fail
		}
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "provider_invocation_failed",
			fmt.Sprintf("claude invocation failed: %v; stderr: %s", runErr, truncate(stderrBuf.String(), 2000)))
		if parsed, err := parseClaudeEnvelope(stdout); err == nil {
			fail.Error.Message = d.explainRejectedToken(parsed, fail.Error.Message)
		}
		fail.Continuation = resumeFloor(resumeContinuation, "")
		var notStarted *notStartedError
		if errors.As(runErr, &notStarted) && fail.Error != nil {
			fail.Error.ProviderNotStarted = true
		}
		return driver.MarkCheckFailed(fail, runErr)
	}
	parsed, perr := parseClaudeEnvelope(stdout)
	if perr != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "capture_failed", perr.Error())
		fail.Continuation = resumeFloor(resumeContinuation, "")
		return fail
	}
	return d.envelopeFromParsed(e, model, parsed, startedAt, endedAt, resumeContinuation)
}

func (d *Driver) explainRejectedToken(parsed *claudeParsed, msg string) string {
	if parsed.ErrorMsg == "authentication_failed" && d.lastSeatIdentity.AuthSource == setupTokenLogin {
		return setupTokenRejected + ". (" + msg + ")"
	}
	return msg
}

func resumeFloor(resume *envelope.Continuation, providerID string) envelope.Continuation {
	if resume == nil {
		return envelope.NoneContinuation()
	}
	if providerID != "" {
		sid := providerID
		return envelope.Continuation{Kind: continuationKind, ID: &sid, Scope: envelope.ScopeAnySession}
	}
	return *resume
}

func successContinuation(resume *envelope.Continuation, providerID string) envelope.Continuation {
	if providerID != "" {
		sid := providerID
		return envelope.Continuation{Kind: continuationKind, ID: &sid, Scope: envelope.ScopeAnySession}
	}
	if resume != nil {
		return *resume
	}
	return envelope.NoneContinuation()
}

func (d *Driver) envelopeFromParsed(e *driver.Engagement, model string, parsed *claudeParsed, startedAt, endedAt time.Time, resume *envelope.Continuation) *envelope.Envelope {
	if parsed.Refused {
		category := parsed.RefusalCategory
		if category == "" {
			category = "unspecified"
		}
		msg := fmt.Sprintf("claude declined the request in-band (api_refusal_category=%s)", category)
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusRefused, refusal.CodeProviderRefused, msg)
		fail.Usage.Billing = parsed.Billing
		if parsed.Body != "" {
			if ref, werr := blob.Write(d.cfg.BlobRoot, []byte(parsed.Body)); werr == nil {
				fail.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
			}
		}
		fail.Continuation = resumeFloor(resume, parsed.SessionID)
		return fail
	}

	if parsed.IsError {
		msg := parsed.ErrorMsg
		if msg == "" {
			msg = "claude reported a turn-level error"
		}
		msg = d.explainRejectedToken(parsed, msg)
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "seat_unavailable", msg)
		fail.Usage.Billing = parsed.Billing
		fail.Continuation = resumeFloor(resume, parsed.SessionID)
		return fail
	}

	if parsed.Body == "" {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "capture_failed",
			"claude produced no result or assistant text")
		fail.Usage.Billing = parsed.Billing
		fail.Continuation = resumeFloor(resume, parsed.SessionID)
		return fail
	}

	var modelInfo envelope.Model
	var switchWarnings []envelope.Warning
	switch {
	case parsed.Observed == "":
		modelInfo = envelope.UnverifiedModel(model)
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: claude did not report which model ran\n")
	case parsed.FallbackCategory != "" || SessionModelSwitched(parsed.SessionModel, parsed.Observed):
		o := parsed.Observed
		src := "assistant_message_model"
		modelInfo = envelope.Model{Requested: model, Observed: &o, Verification: envelope.Mismatch, Source: &src}
		switchWarnings = append(switchWarnings, d.sessionModelSwitchWarning(model, parsed))
	case ModelMatches(model, parsed.Observed):
		o := parsed.Observed
		s := "assistant_message_model"
		modelInfo = envelope.Model{Requested: model, Observed: &o, Verification: envelope.Observed, Source: &s}
	default:
		o := parsed.Observed
		s := "assistant_message_model"
		modelInfo = envelope.Model{Requested: model, Observed: &o, Verification: envelope.Mismatch, Source: &s}
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: claude ran %q; %q was requested\n", parsed.Observed, model)
	}

	ref, err := blob.Write(d.cfg.BlobRoot, []byte(parsed.Body))
	if err != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "capture_failed",
			fmt.Sprintf("failed to archive response blob: %v", err))
		fail.Usage.Billing = parsed.Billing
		fail.Continuation = resumeFloor(resume, parsed.SessionID)
		return fail
	}

	continuation := successContinuation(resume, parsed.SessionID)

	usage := envelope.UnreportedUsage()
	if parsed.Usage != nil {
		usage = *parsed.Usage
	}
	usage.Billing = parsed.Billing
	if parsed.Billing.Mode == envelope.BillingSubscription {
		charged := int64(0)
		usage.ChargedMicros = &charged
	}

	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(d.Seat()),
		DriverTier:      string(d.Tier()),
		Status:          envelope.StatusSuccess,
		Continuation:    continuation,
		Model:           modelInfo,
		Usage:           usage,
		Response: &envelope.Response{
			SHA256:   ref.SHA256,
			Store:    blob.StoreName,
			BlobPath: ref.Path,
			Bytes:    ref.Bytes,
		},
		StartedAt: startedAt.Format(time.RFC3339),
		EndedAt:   endedAt.Format(time.RFC3339),
		Warnings:  switchWarnings,
	}
	if d.cfg.WorkspaceWrite && editsRefused(parsed.Denied, resolveDir(e)) {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeEditsRefused, Message: editsRefusedText})
	}
	return env
}

const editsRefusedText = "Claude refused to change files in this hire's own worktree, which peer allows. That is a fault in peer or in this version of Claude, not in your request. Use another agent for now."

func editsRefused(denied []deniedEdit, worktree string) bool {
	return worktree != "" && slices.ContainsFunc(denied, func(d deniedEdit) bool {
		rest, inside := strings.CutPrefix(filepath.Clean(d.path), worktree+string(filepath.Separator))
		// Claude guards .git, .claude and the like by design.
		return inside && !strings.Contains(string(filepath.Separator)+rest, string(filepath.Separator)+".")
	})
}

const warningCodeSessionModelSwitched = "claude_session_model_switched"

func (d *Driver) sessionModelSwitchWarning(requested string, parsed *claudeParsed) envelope.Warning {
	from := parsed.SessionModel
	if from == "" {
		from = requested
	}
	msg := fmt.Sprintf("claude answered on %q, not the %q this session started on", parsed.Observed, from)
	if parsed.FallbackCategory != "" {
		msg += fmt.Sprintf("; the agent reported a mid-session fallback (api_refusal_category=%s)", parsed.FallbackCategory)
	}
	msg += "; recording the model that answered, with verification=mismatch"
	fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", msg)
	return envelope.Warning{Code: warningCodeSessionModelSwitched, Message: msg}
}

func (d *Driver) buildFailureEnvelope(e *driver.Engagement, model string, startedAt, endedAt time.Time, status envelope.Status, code, msg string) *envelope.Envelope {
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(d.Seat()),
		DriverTier:      string(d.Tier()),
		Status:          status,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(model),
		Usage:           envelope.CaptureFailedUsage(),
		Error:           &envelope.Error{Code: code, Message: msg},
		StartedAt:       startedAt.Format(time.RFC3339),
		EndedAt:         endedAt.Format(time.RFC3339),
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// SetVersionProbe replaces Fence's version probe; nil restores the default.
func (d *Driver) SetVersionProbe(probe func() string) { d.cfg.VersionProbe = probe }

// Invoke runs `claude --print --output-format stream-json --verbose` for
// the given brief and normalizes the result into an envelope (the switch
// to streaming is what makes the roster gate, roster.go, possible at all —
// see invocationArgs's own doc comment).
//
// A fresh session id is minted and pinned via --session-id so the turn is
// addressable for Resume even though this is the first call — verified:
// --session-id accepts a caller-supplied UUID and the resulting session_id
// in the envelope matches it exactly, letting the launch transaction
// record the continuation handle before it needs it.
//
// toolClosureArgs() (--tools=Read,Glob,Grep, --strict-mcp-config,
// --restricted) is the mechanism Fence() reports, and supersedes the old
// --permission-mode plan / --disallowedTools open denylist this driver no
// longer passes (see claude.go's Fence() doc comment). Nothing here uses
// --dangerously-skip-permissions or --allow-dangerously-skip-permissions —
// the remaining Read/Grep/Glob tools did not require an interactive
// approval in any probe run, so no bypass flag was needed to keep this
// headless.
func (d *Driver) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	d.announceWarnings()
	env, err := d.invoke(ctx, e, brief)
	return d.recordWarnings(env), err
}

// Resume calls `claude --print --resume <session-id> --output-format
// stream-json --verbose` (see invocationArgs's own doc comment for why the
// switch to streaming was necessary).
//
// Verified live against claude CLI 2.1.223: a session minted by a first
// Invoke (pinned via --session-id, persistence left on) is re-enterable by
// session id from a fresh, unrelated process and correctly recalls prior
// turn context. schemas/envelope.v1.json's continuation.kind enum has no
// dedicated kind for a cross-session-resumable tier-1 claude session; this
// driver uses "session", the closest available value, and flags the
// mismatch rather than silently picking one.
func (d *Driver) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	d.announceWarnings()
	env, err := d.resume(ctx, e, msg)
	return d.recordWarnings(env), err
}

func (d *Driver) UntestedVersionWarning() string {
	if d.platform != "windows" {
		return ""
	}
	return d.warning
}

func (d *Driver) announceWarnings() {
	if d.warning != "" {
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", d.warning)
	}
	if ignored := IgnoredSetupToken(d.environ()); ignored != "" {
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", ignored)
	}
}

func (d *Driver) recordWarnings(env *envelope.Envelope) *envelope.Envelope {
	if env != nil && d.warning != "" {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeSeatVersionUntested, Message: d.warning})
	}
	if ignored := IgnoredSetupToken(d.environ()); env != nil && ignored != "" {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeSetupTokenIgnored, Message: ignored})
	}
	return env
}
