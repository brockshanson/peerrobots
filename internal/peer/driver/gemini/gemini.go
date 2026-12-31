// Package gemini implements the contracts §2.2 Launcher interface for the
// gemini seat, via the Antigravity CLI (agy) — never the bare `gemini` CLI,
// which was EOL'd for Pro/Ultra on 2026-06-18. It is a tier-1
// (process-scoped) driver, structured the same way as
// internal/peer/driver/codex: Invoke launches a real `agy` subprocess and
// normalizes its output into a contracts §3 envelope on every turn.
//
// agy has no structural sandbox in headless print mode: `--mode plan` is a
// behavioral hint to the model, not a permission gate, and PreToolUse/
// PostToolUse hooks never fire in print mode. So unlike codex's `--sandbox
// read-only`, this driver's Fence() reports every slat as `honor` except
// the one this code path structurally never touches (ledger) — see Fence's
// doc comment.
package gemini

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/oneline"
	"github.com/peerrobots/peerrobots/internal/peer/sitepipe"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/driver/standins"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

// Config configures a Driver instance. All fields have working zero-value
// defaults except Runner, which defaults to ExecRunner{} when nil.
type Config struct {
	Runner Runner
	// Hidden lists the files the seat may not read; nil hides none.
	Hidden hidden.Source
	// BlobRoot is the content-addressed store root for captured responses.
	BlobRoot string
	// SessionRoot holds each engagement's conversation between turns, one
	// folder per engagement. The scoped HOME that agy writes it to is deleted
	// after every turn.
	SessionRoot string
	// Stderr receives driver diagnostics. Defaults to os.Stderr.
	Stderr io.Writer
	// CreateTemp creates agy's temporary log file. Defaults to os.CreateTemp.
	// It is injectable so a capture setup failure can be tested without
	// depending on process-wide TMPDIR permissions.
	CreateTemp func(dir, pattern string) (*os.File, error)
	// Getenv is injected for testability; defaults to os.Getenv.
	Getenv func(string) string
	// VersionProbe returns the raw `agy --version` output, or "" when it
	// cannot be obtained. Nil uses the bound binary's production probe.
	// It lets callers that receive an already-resolved Driver keep offline
	// fixture runs from executing an operator-installed seat binary.
	VersionProbe func() string
	freezeAgy    func(agyBinary) (frozenAgy, error)
	checkJob     func(context.Context, *Driver, *selfcheck.Store, selfcheck.Key, string) error
	// AddDir is the directory agy is granted filesystem access to
	// (`--add-dir`, mandatory — without it, writes silently land in
	// ~/.gemini/antigravity-cli/scratch/ instead of anywhere the caller can
	// see). Defaults to the process's own working directory, which a turn refuses
	// unless it is a repository root.
	AddDir string
	// AllowFallback downgrades a resolved/requested model mismatch from a
	// hard mismatch classification's usual treatment; it does not change
	// envelope truth (a mismatch is still recorded honestly either way,
	// contracts P5) — it only silences the stderr warning, mirroring
	// gemini-consult.sh's PEER_AGY_ALLOW_FALLBACK.
	AllowFallback bool
	// ProviderPidCallback is the spawn-time pid sink — mirrors codex.Config's
	// field of the same name. Set post-construction via
	// SetProviderPidCallback.
	ProviderPidCallback func(pid int)
	// TelemetryEmitter is the mid-run telemetry sink. nil (the zero-value
	// default) is exactly today's behaviour. Invoke/Resume build a fresh
	// *provstream.Tap per call (keyed on e.EngagementID) when non-nil — see
	// codex.Config's mirror field for the full chicken-and-egg rationale
	// (the launcher is built before the engagement id is minted). Set by
	// internal/peer/engage/ask.go for `ask`; `hire` is a follow-up.
	TelemetryEmitter provstream.Emitter
	// WorkspaceWrite selects the hire-shaped posture: --mode accept-edits
	// so the sandboxed shell may write, and a scoped-HOME settings file
	// with toolPermission: proceed-in-sandbox. False (the default) is the
	// `ask` posture — no --mode flag, so agy's default request-review
	// applies and every shell command hard-denies in print mode. Mirrors
	// codex.Config.WorkspaceWrite.
	WorkspaceWrite bool
	// Ask marks a launcher that never runs a hire.
	Ask      bool
	OwnFence bool
	// RealHome is the user's actual home directory, the source of the
	// oauth token the scoped HOME symlinks. Defaults to os.UserHomeDir.
	// Injected for testability.
	RealHome string
	// Environ returns the base environment the scoped HOME is layered
	// onto. Defaults to os.Environ. Injected for testability.
	Environ func() []string
	// NestProber overrides the Fence()/Invoke-time sandbox-exec nest probe
	// (nest_probe.go). nil (a bare Driver) resolves to DefaultNestProber,
	// the real prober that shells out to /usr/bin/sandbox-exec. Tests
	// inject a fake here — never the real prober — so `go test` never
	// depends on this host's own Seatbelt state (this host's agent session
	// may itself be sandboxed).
	NestProber NestProber
	// StreamJSON flips the wire format from --output-format json to
	// --output-format stream-json. Defaults false — `ask`'s wiring turns it
	// on explicitly once a Tap is present (see engage/ask.go), since a
	// stream without a tap to consume it buys nothing and the blocking
	// wire is the simpler, longer-proven path for a driver with no
	// telemetry consumer.
	StreamJSON bool
	// SignInProbe overrides the scoped credential-descriptor preflight. It
	// exists for hermetic tests; nil always runs the production probe.
	SignInProbe driver.SignInProbe
	// KeychainItemProbe makes the Darwin metadata-only credential lookup
	// injectable. It receives the scoped environment and service identifier;
	// it must never return a credential value.
	KeychainItemProbe func(context.Context, []string, string) error
}

// Driver is the gemini (agy) Launcher.
type Driver struct {
	followUp   bool
	agentsLink driver.AgentsLink
	driver.KeptCopy
	cfg               Config
	lastCoverage      provstream.Coverage
	spawnEnvFinalizer driver.SpawnEnvFinalizer
	lastSeatIdentity  driver.SeatIdentity
	lastSeatVersion   string
	lastFence         fenceVerdict
	lastFenceSet      bool
	untested          string
	boundAgy          agyBinary
	boundAgyErr       error
	boundAgySet       bool
	web               bool
	sites             []string
	siteLog           func(siteproxy.Event)
	jobFence          bool
	plainJob          bool
	viewLimit         bool
	agyLimit          bool
	projectReads      bool
	opensProject      bool
	fileRule          string
	standIn           bool
	moreToTry         func(fenced bool) string
	heldRules         *jobRules
}

// TelemetryCoverage returns the parse-coverage summary from the most
// recent Invoke/Resume call. See codex.Driver.TelemetryCoverage's doc
// comment (spec §3c Option C2, deviated).
func (d *Driver) TelemetryCoverage() provstream.Coverage { return d.lastCoverage }

// EnableTelemetry turns on mid-run telemetry AND flips the wire format to
// stream-json (see outputFormat's doc comment). Mirrors
// codex.Driver.EnableTelemetry's doc comment for why this is a
// post-construction setter rather than a Config field the caller fills in
// up front. A launcher that never has this called stays on the blocking
// --output-format json wire exactly as today.
func (d *Driver) EnableTelemetry(e provstream.Emitter) {
	d.cfg.TelemetryEmitter = e
	d.cfg.StreamJSON = true
}

// SetProviderPidCallback implements the engage package's optional
// providerPidReceiver interface — mirrors codex.Driver's method of the
// same name. Both Invoke and Resume
// read d.cfg.ProviderPidCallback (gemini is the one seat with two
// Runner.Run call sites), so this reaches both from one setter.
func (d *Driver) SetProviderPidCallback(cb func(pid int)) { d.cfg.ProviderPidCallback = cb }

// SetVersionProbe replaces Fence's version probe for this Driver instance.
// Passing nil restores the production probe over the binary Fence bound.
func (d *Driver) SetVersionProbe(probe func() string) { d.cfg.VersionProbe = probe }

// SetSignInProbe overrides the zero-quota sign-in probe. Nil restores the
// production probe; it is intended for hermetic tests of an outer workflow.
func (d *Driver) SetSignInProbe(probe driver.SignInProbe) { d.cfg.SignInProbe = probe }

const continuationKind = "conversation"

// New builds a gemini Driver, filling in zero-value defaults.
func New(cfg Config) *Driver {
	sweepStaleFrozenAgyCopies(os.TempDir())
	if cfg.Runner == nil {
		cfg.Runner = ExecRunner{}
		if cfg.checkJob == nil && !standins.Only {
			cfg.checkJob = checkJob
		}
	}
	if cfg.BlobRoot == "" {
		cfg.BlobRoot = stateroot.Path("blobs")
	}
	if cfg.SessionRoot == "" {
		cfg.SessionRoot = stateroot.Path("gemini-sessions")
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.CreateTemp == nil {
		cfg.CreateTemp = os.CreateTemp
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Environ == nil {
		cfg.Environ = os.Environ
	}
	if cfg.AddDir == "" {
		if wd, err := defaultAddDir(); err == nil {
			cfg.AddDir = wd
		} else {
			cfg.AddDir = "."
		}
	}
	d := &Driver{cfg: cfg, spawnEnvFinalizer: driver.FinalizeSpawnEnv}
	d.ResetLimits()
	return d
}

var _ driver.Launcher = (*Driver)(nil)
var _ driver.SignInPreflighter = (*Driver)(nil)
var _ driver.UntestedVersionWarner = (*Driver)(nil)

func (d *Driver) Seat() driver.SeatID { return "gemini" }
func (d *Driver) Tier() driver.Tier   { return driver.TierProcess }

func (d *Driver) SeatIdentity() driver.SeatIdentity {
	return d.lastSeatIdentity
}

func (d *Driver) recordSeatIdentity(path string) {
	d.lastSeatIdentity = driver.IdentityForExecutable(path, d.lastSeatVersion, "scoped_home_oauth", d.Tier())
}

func (d *Driver) recordFrozenSeatIdentity(frozen frozenAgy) {
	d.lastSeatIdentity = driver.IdentityForSHA256(frozen.pin.SHA, d.lastSeatVersion, "scoped_home_oauth", d.Tier())
}

// Fence reports what this driver actually wires into the `agy` invocation
// below — never an aspirational profile (contracts §2.2).
//
// Nine behavioural cells in fence_probe_test.go have measured this
// driver's fence, so the ceiling comes from deriveGeminiCeiling
// (ceiling.go), where every Detail names the probe test and the agy
// version behind it and every unmeasured half is held at honor on purpose.
//
// The agy the ceiling is derived from is resolved once here and bound on
// the Driver, so the spawn runs the binary that was measured rather than
// whatever PATH names at exec time.
func (d *Driver) Fence(req fence.Request) (fence.Profile, error) {
	ceiling := d.boundCeiling()
	d.claimShellOff(ceiling)
	if d.viewLimit {
		ceiling[fence.SlatFS] = readLimitedFS(ceiling[fence.SlatFS], d.viewScope())
	}
	if d.agyLimit {
		ceiling[fence.SlatFS] = windowsReadLimitedFS(ceiling[fence.SlatFS])
	}
	refuser := "agy's own rules and shell sandbox refuse the read"
	if d.jobFence {
		ceiling, refuser = jobFenceText(ceiling, d.cfg.Ask, d.plainJob, d.projectReads), "agy's own rules and "+jobFenceName+" refuse the read"
	}
	if v := CheckAgyVersion(d.lastSeatVersion); d.checked() && UntestedVersionWarning(v.Installed, runtime.GOOS) != "" {
		ceiling = driver.NoteCheckedVersion(ceiling, "agy", v.Installed, v.Pin)
	}
	d.cfg.Hidden.Claim(ceiling, d.HidesFiles(), refuser)
	return d.grant(req, ceiling)
}

// CheckInstalled reports only an agy that cannot be found.
func (d *Driver) CheckInstalled() error {
	if d.cfg.VersionProbe != nil {
		return nil
	}
	if bin, err := d.resolveAgy(); err == nil && !bin.resolved() {
		return driver.SeatMissingError(d.Seat(), "agy")
	}
	return nil
}

// LaunchReach implements driver.ReachReporter. The read-only posture refuses
// every command before it runs.
func (d *Driver) LaunchReach() driver.LaunchReach {
	return driver.LaunchReach{WritesWorkdir: d.cfg.WorkspaceWrite, RunsCommands: d.cfg.WorkspaceWrite && !d.shellOff()}
}

func (d *Driver) HidesFiles() bool { return true }

// CanLimitReads implements driver.ReadLimiter: on the agy version the limit
// was measured on.
func (d *Driver) CanLimitReads() bool {
	if canLimitView(runtime.GOOS) || d.cfg.Ask && d.agyCanLimit() {
		return true
	}
	return d.cfg.Ask && d.cfg.WorkspaceWrite && runtime.GOOS == "darwin" && agyJobFenceMeasured == agyVersionMeasured
}

func (d *Driver) LimitReads() bool {
	if d.limitView() {
		return true
	}
	if d.agyLimit = d.cfg.Ask && d.agyCanLimit(); d.agyLimit {
		return true
	}
	d.jobFence = d.CanLimitReads()
	return d.jobFence
}

// CanLimitJobReads implements driver.JobReadLimiter: on the agy version peer's
// own fence was measured on.
func (d *Driver) CanLimitJobReads() bool {
	if !d.cfg.Ask && (d.cfg.WorkspaceWrite && canLimitView(runtime.GOOS) || d.agyCanLimit()) {
		return true
	}
	return !d.cfg.Ask && d.cfg.WorkspaceWrite && runtime.GOOS == "darwin" && agyJobFenceMeasured == agyVersionMeasured
}

// LimitJobReads on macOS starts agy inside peer's own fence instead of agy's shell
// sandbox: commands read and write the job's folder and reach no network.
func (d *Driver) LimitJobReads() bool {
	if d.CanLimitJobReads() && d.limitView() {
		return true
	}
	if d.agyLimit = !d.cfg.Ask && d.agyCanLimit(); d.agyLimit {
		return true
	}
	d.jobFence, d.plainJob = d.CanLimitJobReads(), false
	return d.jobFence
}

// agy's own sandbox keeps a hire to its worktree on Linux and Windows.
func (d *Driver) KeepsJobReads() bool {
	return !d.cfg.Ask && d.cfg.WorkspaceWrite && (runtime.GOOS != "darwin" || d.jobFence)
}

func (d *Driver) boundCeiling() fence.Ceiling {
	bin, err := d.resolveAgy()
	d.boundAgy, d.boundAgyErr, d.boundAgySet = bin, err, true
	d.untested = ""
	if err != nil {
		return withCollapseText(honorEverything(d.cfg.WorkspaceWrite, fmt.Sprintf(
			"no limit carries a structural claim because %v; it never falls back to agy on PATH", err)),
			"peer could not find a usable agy binary", resolveFailedHow(err))
	}
	versionProbe := d.cfg.VersionProbe
	if versionProbe == nil {
		versionProbe = func() string { return probeBoundAgyVersion(bin) }
	}
	version := versionProbe()
	d.lastSeatVersion = CheckAgyVersion(version).Installed
	d.recordSeatIdentity(bin.Path)
	verdict := d.claimVerdict()
	d.noteUntested(version, verdict)
	drift := CheckAgyVersion(version)
	if d.checked() && UntestedVersionWarning(version, runtime.GOOS) != "" {
		return deriveGeminiCeiling(agyPinFor(runtime.GOOS), verdict, d.cfg.WorkspaceWrite, "")
	}
	ceiling := deriveGeminiCeiling(version, verdict, d.cfg.WorkspaceWrite, "")
	if bin.resolved() && !drift.Absent && !drift.Drifted {
		annotateAgySource(ceiling, bin)
	}
	return ceiling
}

func (d *Driver) UntestedVersionWarning() string { return d.untested }

// LimitAdvice implements driver.LimitAdvisor.
func (d *Driver) LimitAdvice() string {
	if d.verifyNestSafety().HardRefuse {
		return "peer is running inside another macOS sandbox, such as an agent's own shell, where agy's cannot start. Run peer outside it, or use another agent"
	}
	if d.untested == "" {
		return ""
	}
	v := CheckAgyVersion(d.lastSeatVersion)
	fix := "Run agy update, or use another agent"
	if v.Newer {
		fix = "Use another agent, or look for a newer peer release"
	}
	return driver.UntestedVersionAdvice("agy", v.Installed, v.Pin, fix)
}

func (d *Driver) checked() bool {
	return d.cfg.checkJob != nil && !d.standIn && (d.jobFence || runtime.GOOS == "linux" && linuxBwrapProber().OK ||
		d.checksOnWindows(runtime.GOOS))
}

func (d *Driver) checksOnWindows(platform string) bool {
	return platform == "windows" && d.cfg.WorkspaceWrite && !d.web
}

func (d *Driver) noteUntested(version string, verdict fenceVerdict) {
	d.untested = ""
	if !d.checked() && collapseGate(version, verdict, runtime.GOOS) == GateVersion {
		d.untested = UntestedVersionWarning(version, runtime.GOOS)
	}
}

func (d *Driver) announceUntested(verdict fenceVerdict) {
	d.noteUntested(d.lastSeatVersion, verdict)
	if d.untested != "" {
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", d.untested)
	}
}

func (d *Driver) recordUntested(env *envelope.Envelope) {
	if env != nil && d.untested != "" {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeSeatVersionUntested, Message: d.untested})
	}
}

// RehearseFence resolves and binds agy as Fence() does, then runs the same
// spawn-time rehearsal claimVerdict runs before a claim is printed. It is
// local only: a scratch directory, the scoped HOME, the nest probe; no model
// call and no write to the caller's checkout. doctor uses it so a host where
// ask would collapse gemini to honor never reads ready.
func (d *Driver) RehearseFence() (check FenceCheck) {
	bin, err := d.resolveAgy()
	d.boundAgy, d.boundAgyErr, d.boundAgySet = bin, err, true
	if err != nil {
		return FenceCheck{Reason: fmt.Sprintf("no usable agy binary: %v", err)}
	}
	frozen, err := d.freezeForSpawn(bin)
	if err != nil {
		return FenceCheck{Reason: err.Error()}
	}
	defer func() {
		if err := frozen.close(); err != nil {
			check = FenceCheck{Reason: fmt.Sprintf("could not clean up the frozen agy rehearsal copy: %v", err)}
		}
	}()
	d.boundAgy = frozen.binary
	defer func() { d.boundAgy = bin }()
	if err := frozen.verify(); err != nil {
		return FenceCheck{Reason: err.Error()}
	}
	v := d.claimVerdict()
	return FenceCheck{Verified: v.Verified, Reason: v.Reason, FrozenSHA256: frozen.pin.SHA}
}

func annotateAgySource(c fence.Ceiling, bin agyBinary) {
	for slat, p := range c {
		if p.Detail == nil {
			continue
		}
		detail := *p.Detail + "; " + bin.sourceClause()
		p.Detail = &detail
		if p.How != "" {
			p.How += "; " + bin.sourceClause()
		}
		c[slat] = p
	}
}

func (d *Driver) resolveAgy() (agyBinary, error) {
	if p := d.Program(); p != "" {
		b, err := bindAgyPath(p, agySourceStore)
		if err != nil {
			return agyBinary{}, err
		}
		return b.checkStored(p)
	}
	return resolveAgy(d.cfg.Getenv)
}

func (d *Driver) spawnAgy() (agyBinary, error) {
	if d.boundAgySet {
		return d.boundAgy, d.boundAgyErr
	}
	return d.resolveAgy()
}

func (d *Driver) authLocationVersion() string {
	if d.lastSeatVersion != "" {
		return d.lastSeatVersion
	}
	versionProbe := d.cfg.VersionProbe
	if versionProbe == nil {
		bin, err := d.spawnAgy()
		if err != nil {
			return ""
		}
		versionProbe = func() string { return probeBoundAgyVersion(bin) }
	}
	if version := normalizeAgyVersion(versionProbe()); version != "" {
		d.lastSeatVersion = version
		return version
	}
	return ""
}

func (d *Driver) freezeForSpawn(bin agyBinary) (frozenAgy, error) {
	if d.cfg.freezeAgy != nil {
		return d.cfg.freezeAgy(bin)
	}
	return freezeAgyBinary(bin)
}

func freezeFailureCode(err error) string {
	if errors.Is(err, errAgyChanged) {
		return "driver_contract_violation"
	}
	return "fence_setup_failed"
}

func (d *Driver) claimVerdict() fenceVerdict {
	if d.lastFenceSet {
		return d.lastFence
	}
	mode := d.fenceMode()

	// Under the state root, like real worktrees: under a temp dir it always reads unverified on darwin.
	rehearsalRoot := OutsideTemp(filepath.Join(stateroot.FromEnv(d.cfg.Getenv), "fence-rehearsal"), d.cfg.Getenv)
	if err := stateroot.MkdirAll(rehearsalRoot, 0o700); err != nil {
		return fenceVerdict{Reason: fmt.Sprintf("cannot stage a directory to verify the fence against: %v", err)}
	}
	addDir, err := os.MkdirTemp(rehearsalRoot, "peer-agy-fence-rehearsal-")
	if err != nil {
		return fenceVerdict{Reason: fmt.Sprintf("cannot stage a directory to verify the fence against: %v", err)}
	}
	defer os.RemoveAll(addDir)

	realHome := d.cfg.RealHome
	if realHome == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return fenceVerdict{Reason: fmt.Sprintf("cannot locate the real home the scoped HOME links auth from: %v", err)}
		}
		realHome = h
	}

	sh, err := newScopedHomeForVersion(mode, realHome, addDir, d.authLocationVersion())
	if err != nil {
		return fenceVerdict{Reason: fmt.Sprintf("the driver could not author its own agy config: %v", err)}
	}
	defer sh.Close()

	if d.walled() {
		if err := d.wall(sh); err != nil {
			return fenceVerdict{Reason: fmt.Sprintf("the driver could not author its own agy config: %v", err)}
		}
	}
	rehearsedArgs := d.fenceArgsFor(mode, addDir, sh.AgentID)
	verdict := verifyFence(rehearsedArgs, mode, sh, addDir)
	if nestVerdict := d.verifyNestSafety(); nestVerdict.HardRefuse {
		verdict = nestVerdict
	}
	if verdict.Verified {
		verdict = verifyLinuxUserns(runtime.GOOS, d.boundAgy.spawnPath())
	}
	if verdict.Verified && d.jobFence {
		d.heldRules = nil
		if path, err := lookPathSandboxExec(); err != nil {
			verdict = fenceVerdict{Reason: "the job fence needs sandbox-exec: " + err.Error()}
		} else if err := d.rulesHold(context.Background(), path); err != nil {
			verdict = fenceVerdict{Reason: err.Error()}
		}
	} else if verdict.Verified && outerWrapperEnabled(runtime.GOOS) {
		spawn, spawnErr := buildOuterSpawn(sh, addDir, runtime.GOOS, d.cfg.Getenv, d.boundAgy.spawnPath(), rehearsedArgs)
		if spawnErr != nil {
			return fenceVerdict{Reason: fmt.Sprintf("could not rehearse the outer seatbelt wrapper: %v", spawnErr)}
		}
		if spawn.wrapped() {
			verdict = verifyOuterWrapper(spawn.Path, spawn.profilePath, spawn.worktree, spawn.homeDir, spawn.tmpdirReal)
		}
	}
	if !verdict.Verified {
		return verdict
	}
	env := d.finalizeFenceEnv(sh, runtime.GOOS)
	if v := verifyEnvAllowlist(env); !v.Verified {
		return v
	}
	return verifyHomeRedirect(env, sh.Root)
}

// Capture is not separately used by this driver's Invoke (which captures
// inline); implemented to satisfy driver.Driver for a raw stream captured by
// some other caller.
func (d *Driver) Capture(_ context.Context, raw io.Reader, e *driver.Engagement) (*envelope.Envelope, error) {
	data, err := io.ReadAll(raw)
	if err != nil {
		return nil, fmt.Errorf("gemini: read raw stream: %w", err)
	}
	env, parseErr := d.parseEnvelope(data)
	if parseErr != nil {
		return d.buildFailureEnvelope(e, e.ModelRequested, time.Now().UTC(), time.Now().UTC(),
			envelope.StatusError, "capture_failed", parseErr.Error()), nil
	}
	return d.envelopeFromAgy(e, env, nil, "", time.Now().UTC(), time.Now().UTC(), "", nil)
}

// Resume calls `agy --conversation <id> -p "<msg>"` — verified live
// 2026-08-06 against agy 1.1.10: a conversation minted by a first Invoke can
// be re-entered by conversation_id and recalls prior turn context. This
// hardens contracts §2.2's "○ (expected, unverified)" for the agy seat to
// "✓, empirically confirmed" (that row was already ✓ for gemini; this
// driver is what makes it true rather than aspirational).
func (d *Driver) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	if e.Continuation == nil || e.Continuation.ID == nil || *e.Continuation.ID == "" {
		return d.buildFailureEnvelope(e, e.ModelRequested, time.Now().UTC(), time.Now().UTC(),
			envelope.StatusError, "driver_contract_violation",
			"gemini: Resume called with no prior conversation_id on the engagement"), nil
	}
	startedAt := time.Now().UTC()
	model := d.resolveModel(e)
	cid := *e.Continuation.ID
	resumeContinuation := envelope.Continuation{Kind: continuationKind, ID: &cid, Scope: envelope.ScopeAnySession}
	bin, binErr := d.spawnAgy()
	if binErr != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "fence_setup_failed", binErr.Error())
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	frozen, freezeErr := d.freezeForSpawn(bin)
	if freezeErr != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, freezeFailureCode(freezeErr), freezeErr.Error())
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	d.recordFrozenSeatIdentity(frozen)
	defer func() {
		if err := frozen.close(); err != nil {
			fmt.Fprintf(d.cfg.Stderr, "gemini: warning: could not clean up the frozen agy copy: %v\n", err)
		}
	}()

	logPath, cleanup, err := d.newLogFile()
	if err != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "capture_failed", fmt.Sprintf("gemini: create agy log-file temp: %v", err))
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	defer cleanup()

	dir, addDir := d.resolveDirs(e)
	printTimeout := resolvePrintTimeout(ctx, d.cfg.Getenv)

	mode := d.fenceMode()
	if err := d.checkWorkspace(addDir, e.OwnScratch); err != nil {
		fail := d.notStartedEnvelope(e, model, startedAt, err.Error())
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	open, err := d.open(e, addDir)
	if err != nil {
		fail := d.notStartedEnvelope(e, model, startedAt, err.Error())
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	msg = open.tell(msg)
	d.followUp, d.agentsLink = true, e.AgentsLink
	sh, shErr := d.prepareFence(addDir, e.CloseAlso...)
	if shErr != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "fence_setup_failed", shErr.Error())
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	defer sh.Close()

	if err := d.restoreConversation(e, sh, cid); err != nil {
		reason := fmt.Sprintf("could not restore the saved conversation: %v", err)
		if errors.Is(err, fs.ErrNotExist) {
			reason = "peer has no saved conversation for this engagement; start a new peer ask that quotes the prior answer"
		}
		fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "session_not_kept", reason)
		fail.Continuation = resumeContinuation
		fail.Error.ProviderNotStarted = true
		return fail, nil
	}

	args := []string{
		"--conversation", *e.Continuation.ID,
		"-p", msg,
		"--model", model,
		"--output-format", d.outputFormatFor(e),
		"--disable-slash-commands",
		"--log-file", logPath,
		"--print-timeout", printTimeout.String(),
	}
	args = append(args, d.fenceArgsFor(mode, addDir, sh.AgentID)...)

	spawn, spawnErr := d.buildSpawn(ctx, sh, addDir, open, frozen.binary.spawnPath(), logPath, args)
	if spawnErr != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "fence_setup_failed", spawnErr.Error())
		fail.Continuation = resumeContinuation
		return driver.MarkCheckFailed(fail, spawnErr), nil
	}
	defer d.FinishKeeping()

	defer func() { _ = spawn.close() }()

	env, verdict := d.finalizeFence(args, mode, sh, addDir, spawn)
	verdict = keepWriteLimit(verdict, e.Fence, addDir)
	d.lastFence, d.lastFenceSet = verdict, true
	if !verdict.Verified && verdict.HardRefuse {
		fail := d.notStartedEnvelope(e, model, startedAt, verdict.Reason)
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	if err := frozen.verify(); err != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "driver_contract_violation", err.Error())
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	guardedEnv, err := d.spawnEnvFinalizer(d.Seat(), env)
	if err != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", err.Error())
		fail.Continuation = resumeContinuation
		return fail, err
	}
	env = driver.WithCaller(d.commandEnv(guardedEnv, sh), e)

	d.announceUntested(verdict)
	if spawn.wrapper == outerWrapperNone && bwrapBack(runtime.GOOS) {
		fail := d.notStartedEnvelope(e, model, startedAt, "gemini: "+outerfence.ErrBwrapBack.Error())
		fail.Continuation = resumeContinuation
		return fail, nil
	}
	tap, mapper := d.newTap(ctx, e)
	var stderrBuf bytes.Buffer
	runCtx, started := spawn.helper.Watch(ctx, d.cfg.ProviderPidCallback)
	stdout, runErr := d.cfg.Runner.Run(runCtx, spawn.Path, spawn.Args, dir, env, &stderrBuf, tap, started)
	runErr = sitepipe.Reason(runCtx, runErr)
	endedAt := time.Now().UTC()
	streamInitModel := d.closeTap(tap, mapper)
	runErr = classifyPrintTimeout(ctx, runErr, stderrBuf.String(), printTimeout)

	logData, _ := driver.ReadCappedVendorLog(logPath)
	result, resultErr := d.finishInvoke(e, model, startedAt, endedAt, stdout, runErr, &stderrBuf, logData, streamInitModel, &resumeContinuation, printTimeout)
	d.archiveFailureLog(result, logData, stderrBuf.Bytes())
	if err := frozen.verify(); err != nil {
		return d.downgradeFrozenAgyHashResult(e, result, err), resultErr
	}
	d.recordUntested(result)
	d.recordMissedSites(result, stdout, spawn.helper)
	d.keepConversation(e, sh, result)
	return result, resultErr
}

func (d *Driver) notStartedEnvelope(e *driver.Engagement, model string, startedAt time.Time, reason string) *envelope.Envelope {
	fail := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", reason)
	fail.Error.ProviderNotStarted = true
	return fail
}

func (d *Driver) resolveDirs(e *driver.Engagement) (dir, addDir string) {
	if e.Workdir != nil && *e.Workdir != "" {
		dir = *e.Workdir
	}
	addDir = d.cfg.AddDir
	if dir != "" {
		addDir = dir
	}
	return dir, addDir
}

func (d *Driver) newTap(ctx context.Context, e *driver.Engagement) (*provstream.Tap, *telemetryMapper) {
	if d.cfg.TelemetryEmitter == nil && e.FirstOutput == nil {
		return nil, nil
	}
	mapper := newTelemetryMapper(d.cfg.BlobRoot)
	tap := provstream.New(ctx, mapper, d.cfg.TelemetryEmitter, e.EngagementID, "gemini",
		provstream.StallConfig{Timeout: provstream.ResolveStallTimeout(d.cfg.Getenv)})
	tap.SetFirstOutputCallback(e.FirstOutput)
	return tap, mapper
}

func (d *Driver) closeTap(tap *provstream.Tap, mapper *telemetryMapper) string {
	if tap == nil {
		return ""
	}
	tap.Close()
	d.lastCoverage = tap.Coverage()
	return mapper.ObservedInitModel()
}

func (d *Driver) archiveFailureLog(env *envelope.Envelope, logData, stderr []byte) {
	raw := append([]byte(nil), logData...)
	if len(logData) > 0 && len(stderr) > 0 {
		raw = append(raw, []byte("\n--- stderr ---\n")...)
	}
	raw = append(raw, stderr...)
	driver.ArchiveFailureLog(d.cfg.BlobRoot, env, raw)
}

func (d *Driver) resolveModel(e *driver.Engagement) string {
	if e.ModelRequested != "" {
		return e.ModelRequested
	}
	return DefaultModel
}

func (d *Driver) newLogFile() (path string, cleanup func(), err error) {
	logFile, err := d.cfg.CreateTemp("", "peerrobots-agy-log-*.log")
	if err != nil {
		return "", nil, err
	}
	path = logFile.Name()
	_ = logFile.Close()
	return path, func() { _ = os.Remove(path) }, nil
}

type agyEnvelope struct {
	ConversationID string            `json:"conversation_id"`
	Status         string            `json:"status"`
	Response       string            `json:"response"`
	Error          string            `json:"error"`
	Usage          agyUsage          `json:"usage"`
	DeniedActions  []agyDeniedAction `json:"denied_actions,omitempty"`
	deniedTargets  []string
}

const (
	warningCodeStreamInitModelMismatch   = "gemini_stream_init_model_mismatch"
	warningCodeStreamInitModelWithoutLog = "gemini_stream_init_model_without_log"
	warningCodeFrozenAgyHashChanged      = "gemini_frozen_agy_hash_changed"
)

type agyDeniedAction struct {
	Action      string `json:"action"`
	DisplayName string `json:"display_name"`
}

var deniedPermission = regexp.MustCompile(`permission check failed for (\w+) "([^"]*)"`)

func deniedTargetFromFrame(s *stepUpdate) string {
	if s == nil || s.State != "ERROR" || s.ToolInfo == nil {
		return ""
	}
	errInfo, _ := s.ToolInfo["error"].(map[string]interface{})
	msg, _ := errInfo["message"].(string)
	m := deniedPermission.FindStringSubmatch(msg)
	if m == nil {
		return ""
	}
	return m[1] + "(" + m[2] + ")"
}

const deniedHint = "agy refuses reads and writes outside the worktree, and .git, .env and .vscode inside it; " +
	"use the git command for git state"

func describeDenial(env *agyEnvelope) string {
	out := formatDeniedActions(env.DeniedActions)
	if len(env.deniedTargets) > 0 {
		out += "; denied: " + strings.Join(env.deniedTargets, ", ")
	}
	return out + ". " + deniedHint
}

func formatDeniedActions(actions []agyDeniedAction) string {
	parts := make([]string, 0, len(actions))
	for _, a := range actions {
		switch {
		case a.Action != "" && a.DisplayName != "":
			parts = append(parts, fmt.Sprintf("%s (%s)", a.Action, a.DisplayName))
		case a.DisplayName != "":
			parts = append(parts, a.DisplayName)
		case a.Action != "":
			parts = append(parts, a.Action)
		}
	}
	return strings.Join(parts, ", ")
}

type agyUsage struct {
	InputTokens     *int64 `json:"input_tokens"`
	OutputTokens    *int64 `json:"output_tokens"`
	ThinkingTokens  *int64 `json:"thinking_tokens"`
	CacheReadTokens *int64 `json:"cache_read_tokens"`
}

func (d *Driver) parseEnvelope(stdout []byte) (*agyEnvelope, error) {
	return parseStreamEnvelope(stdout)
}

func parseStreamEnvelope(stdout []byte) (*agyEnvelope, error) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("gemini: unparseable agy JSON envelope: empty output")
	}

	var probe struct {
		Event string `json:"event"`
	}
	firstDecoder := json.NewDecoder(bytes.NewReader(trimmed))
	if err := firstDecoder.Decode(&probe); err != nil {
		return nil, fmt.Errorf("gemini: unparseable agy JSON envelope: %w", err)
	}

	if probe.Event == "" {
		var env agyEnvelope
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return nil, fmt.Errorf("gemini: unparseable agy JSON envelope: %w", err)
		}
		return &env, nil
	}

	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var resultLine []byte
	var targets []string
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var head struct {
			Event string `json:"event"`
		}
		if json.Unmarshal(line, &head) != nil {
			continue
		}
		if head.Event == "step_update" {
			if f, ok := decodeStreamFrame(line); ok {
				if t := deniedTargetFromFrame(f.StepUpdate); t != "" && !slices.Contains(targets, t) {
					targets = append(targets, t)
				}
			}
		}
		if head.Event == "result" {
			cp := make([]byte, len(line))
			copy(cp, line)
			resultLine = cp
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("gemini: stream-json scan error: %w", err)
	}
	if resultLine == nil {
		return nil, fmt.Errorf("gemini: stream-json output carried no \"result\" event")
	}
	var wrapper struct {
		Result agyEnvelope `json:"result"`
	}
	if err := json.Unmarshal(resultLine, &wrapper); err != nil {
		return nil, fmt.Errorf("gemini: unparseable agy stream result: %w", err)
	}
	wrapper.Result.deniedTargets = targets
	return &wrapper.Result, nil
}

func (d *Driver) outputFormat() string {
	if d.cfg.StreamJSON {
		return "stream-json"
	}
	return "json"
}

func (d *Driver) outputFormatFor(e *driver.Engagement) string {
	if e != nil && e.FirstOutput != nil || d.agyLimit && len(d.sites) > 0 {
		return "stream-json"
	}
	return d.outputFormat()
}

// Invoke runs `agy -p "<brief>" --output-format json` and normalizes the
// result into a §3 envelope. The canonical headless form: the prompt
// immediately after -p, --add-dir mandatory, status checked in the JSON
// envelope (never the exit code alone), --effort never passed (fused into
// the model slug), --disable-slash-commands always set (the brief itself
// may quote a literal "/something").
func (d *Driver) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	startedAt := time.Now().UTC()
	model := d.resolveModel(e)
	bin, binErr := d.spawnAgy()
	if binErr != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "fence_setup_failed", binErr.Error()), nil
	}
	frozen, freezeErr := d.freezeForSpawn(bin)
	if freezeErr != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, freezeFailureCode(freezeErr), freezeErr.Error()), nil
	}
	d.recordFrozenSeatIdentity(frozen)
	defer func() {
		if err := frozen.close(); err != nil {
			fmt.Fprintf(d.cfg.Stderr, "gemini: warning: could not clean up the frozen agy copy: %v\n", err)
		}
	}()

	logPath, cleanup, err := d.newLogFile()
	if err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "capture_failed", fmt.Sprintf("gemini: create agy log-file temp: %v", err)), nil
	}
	defer cleanup()

	dir, addDir := d.resolveDirs(e)

	printTimeout := resolvePrintTimeout(ctx, d.cfg.Getenv)

	mode := d.fenceMode()
	if err := d.checkWorkspace(addDir, e.OwnScratch); err != nil {
		return d.notStartedEnvelope(e, model, startedAt, err.Error()), nil
	}
	open, err := d.open(e, addDir)
	if err != nil {
		return d.notStartedEnvelope(e, model, startedAt, err.Error()), nil
	}
	brief = open.tell(brief)
	d.followUp, d.agentsLink = e.Turn > 1, e.AgentsLink
	sh, shErr := d.prepareFence(addDir, e.CloseAlso...)
	if shErr != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "fence_setup_failed", shErr.Error()), nil
	}
	defer sh.Close()

	args := []string{
		"-p", brief,
		"--model", model,
		"--output-format", d.outputFormatFor(e),
		"--disable-slash-commands",
		"--log-file", logPath,
		"--print-timeout", printTimeout.String(),
	}
	// --dangerously-skip-permissions must never be
	// added to this invocation. It auto-approves the sandbox-bypass prompt
	// (antigravity-cli issue #36, open), so passing it alongside --sandbox
	// yields no containment at all and nothing in the output says so.
	args = append(args, d.fenceArgsFor(mode, addDir, sh.AgentID)...)

	spawn, spawnErr := d.buildSpawn(ctx, sh, addDir, open, frozen.binary.spawnPath(), logPath, args)
	if spawnErr != nil {
		return driver.MarkCheckFailed(d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "fence_setup_failed", spawnErr.Error()), spawnErr), nil
	}
	defer d.FinishKeeping()

	defer func() { _ = spawn.close() }()

	env, verdict := d.finalizeFence(args, mode, sh, addDir, spawn)
	verdict = keepWriteLimit(verdict, e.Fence, addDir)
	d.lastFence, d.lastFenceSet = verdict, true
	if !verdict.Verified && verdict.HardRefuse {
		return d.notStartedEnvelope(e, model, startedAt, verdict.Reason), nil
	}
	if err := frozen.verify(); err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "driver_contract_violation", err.Error()), nil
	}
	guardedEnv, err := d.spawnEnvFinalizer(d.Seat(), env)
	if err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "driver_contract_violation", err.Error()), err
	}
	env = driver.WithCaller(d.commandEnv(guardedEnv, sh), e)

	d.announceUntested(verdict)
	if spawn.wrapper == outerWrapperNone && bwrapBack(runtime.GOOS) {
		return d.notStartedEnvelope(e, model, startedAt, "gemini: "+outerfence.ErrBwrapBack.Error()), nil
	}
	tap, mapper := d.newTap(ctx, e)
	var stderrBuf bytes.Buffer
	runCtx, started := spawn.helper.Watch(ctx, d.cfg.ProviderPidCallback)
	stdout, runErr := d.cfg.Runner.Run(runCtx, spawn.Path, spawn.Args, dir, env, &stderrBuf, tap, started)
	runErr = sitepipe.Reason(runCtx, runErr)
	endedAt := time.Now().UTC()
	streamInitModel := d.closeTap(tap, mapper)
	runErr = classifyPrintTimeout(ctx, runErr, stderrBuf.String(), printTimeout)

	logData, _ := driver.ReadCappedVendorLog(logPath)
	result, resultErr := d.finishInvoke(e, model, startedAt, endedAt, stdout, runErr, &stderrBuf, logData, streamInitModel, nil, printTimeout)
	d.archiveFailureLog(result, logData, stderrBuf.Bytes())
	if err := frozen.verify(); err != nil {
		return d.downgradeFrozenAgyHashResult(e, result, err), resultErr
	}
	d.recordUntested(result)
	d.recordMissedSites(result, stdout, spawn.helper)
	d.keepConversation(e, sh, result)
	return result, resultErr
}

func (d *Driver) finishInvoke(e *driver.Engagement, model string, startedAt, endedAt time.Time, stdout []byte, runErr error, stderrBuf *bytes.Buffer, logData []byte, streamInitModel string, resumeContinuation *envelope.Continuation, printTimeout time.Duration) (*envelope.Envelope, error) {
	if runErr != nil {
		if signin.IsLoginURLError(runErr) {
			fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, signin.Code, signin.Message)
			if parsed, err := d.parseEnvelope(stdout); err == nil {
				fail.Continuation = resumeFloor(resumeContinuation, parsed.ConversationID)
				if parsed.Response != "" {
					if ref, writeErr := blob.Write(d.cfg.BlobRoot, []byte(parsed.Response)); writeErr == nil {
						fail.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
					}
				}
			} else {
				fail.Continuation = resumeFloor(resumeContinuation, "")
			}
			return d.attachStreamInitModelWarnings(fail, streamInitModel, logData), nil
		}
		env, perr := d.parseEnvelope(stdout)
		if perr == nil && env.Status != "" && env.Status != "SUCCESS" {
			if structured, ok := parseAgyStructuredError(stderrBuf.String()); ok {
				msg := env.Error
				if msg == "" {
					msg = fmt.Sprintf("agy status=%q (expected SUCCESS)", env.Status)
				}
				if structured.isContentSafetyRefusal() {
					fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusRefused, refusal.CodeProviderRefused, structured.message(msg))
					if structured.Retryable != nil {
						fail.Error.Retryable = structured.Retryable
					}
					fail.Continuation = resumeFloor(resumeContinuation, env.ConversationID)
					return d.attachStreamInitModelWarnings(fail, streamInitModel, logData), nil
				}
				fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, agyStructuredErrorCode, structured.message(msg))
				if structured.Retryable != nil {
					fail.Error.Retryable = structured.Retryable
				}
				fail.Continuation = resumeFloor(resumeContinuation, env.ConversationID)
				return d.attachStreamInitModelWarnings(fail, streamInitModel, logData), nil
			}
			return d.envelopeFromAgy(e, env, logData, streamInitModel, startedAt, endedAt, stderrBuf.String(), resumeContinuation)
		}
		msg := fmt.Sprintf("agy invocation failed: %v; stderr: %s", runErr, truncate(stderrBuf.String(), 2000))
		var providerHandle *string
		var partialResponse string
		if perr == nil && env.Status == "SUCCESS" {
			if !errors.Is(runErr, errPrintTimeout) {
				msg += "; discarded a SUCCESS-shaped agy envelope from a process that exited non-zero"
			}
			partialResponse = env.Response
			if env.ConversationID != "" {
				h := env.ConversationID
				providerHandle = &h
			}
		}
		code := "provider_invocation_failed"
		var retryable *bool
		if structured, ok := parseAgyStructuredError(stderrBuf.String()); ok {
			code, msg, retryable = agyStructuredErrorCode, structured.message(msg), structured.Retryable
		}
		if errors.Is(runErr, errPrintTimeout) {
			code, msg = "print_timeout_exceeded", printTimeoutMessage(printTimeout, truncate(stderrBuf.String(), 1000), partialResponse)
			retryable = nil
		}
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, code, msg)
		if retryable != nil {
			fail.Error.Retryable = retryable
		}
		fail.Error.ProviderHandle = providerHandle
		fail.Continuation = resumeFloor(resumeContinuation, "")
		return d.attachStreamInitModelWarnings(fail, streamInitModel, logData), nil
	}

	agyEnv, perr := d.parseEnvelope(stdout)
	if perr != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "capture_failed", perr.Error())
		fail.Continuation = resumeFloor(resumeContinuation, "")
		return d.attachStreamInitModelWarnings(fail, streamInitModel, logData), nil
	}
	return d.envelopeFromAgy(e, agyEnv, logData, streamInitModel, startedAt, endedAt, stderrBuf.String(), resumeContinuation)
}

const agyStructuredErrorCode = "agy_structured_error"

type agyStructuredError struct {
	Status     string `json:"status"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	Retryable  *bool  `json:"retryable"`
	ErrorID    string `json:"error_id"`
	HTTPStatus *int   `json:"http_status"`
	GRPCCode   string `json:"grpc_code"`
	ShortError string `json:"short_error"`
	ErrorCode  *int   `json:"error_code"`
	CodeKind   string `json:"code_kind"`
}

func (e agyStructuredError) isContentSafetyRefusal() bool {
	if e.CodeKind != "grpc" || e.Status != "UNKNOWN" || e.ErrorCode == nil || *e.ErrorCode != 2 {
		return false
	}
	return strings.Contains(strings.ToLower(e.ShortError), "blocked by content safety filters")
}

func parseAgyStructuredError(stderr string) (agyStructuredError, bool) {
	sc := bufio.NewScanner(strings.NewReader(stderr))
	sc.Buffer(make([]byte, 1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		at := strings.Index(line, "AGY_ERROR:")
		if at < 0 {
			continue
		}
		payload := strings.TrimSpace(line[at+len("AGY_ERROR:"):])
		var parsed agyStructuredError
		if payload == "" || json.Unmarshal([]byte(payload), &parsed) != nil {
			continue
		}
		return parsed, true
	}
	return agyStructuredError{}, false
}

func (e agyStructuredError) message(base string) string {
	parts := []string{base, "structured AGY_ERROR"}
	for _, field := range []struct{ name, value string }{
		{"status", e.Status},
		{"code", e.Code},
		{"message", e.Message},
		{"short_error", e.ShortError},
		{"error_id", e.ErrorID},
		{"grpc_code", e.GRPCCode},
		{"code_kind", e.CodeKind},
	} {
		if field.value != "" {
			parts = append(parts, field.name+"="+field.value)
		}
	}
	if e.HTTPStatus != nil {
		parts = append(parts, fmt.Sprintf("http_status=%d", *e.HTTPStatus))
	}
	if e.ErrorCode != nil {
		parts = append(parts, fmt.Sprintf("error_code=%d", *e.ErrorCode))
	}
	return strings.Join(parts, "; ")
}

func resumeFloor(resume *envelope.Continuation, providerID string) envelope.Continuation {
	if resume == nil {
		return envelope.NoneContinuation()
	}
	if providerID != "" {
		cid := providerID
		return envelope.Continuation{Kind: continuationKind, ID: &cid, Scope: envelope.ScopeAnySession}
	}
	return *resume
}

func successContinuation(resume *envelope.Continuation, providerID string) envelope.Continuation {
	if providerID != "" {
		cid := providerID
		return envelope.Continuation{Kind: continuationKind, ID: &cid, Scope: envelope.ScopeAnySession}
	}
	if resume != nil {
		return *resume
	}
	return envelope.NoneContinuation()
}

const agySignedOutMessage = "agy is not signed in. peer runs agy headless and will not start its browser sign-in; " +
	"run `agy` once in a terminal to sign in, then retry"

func agySignedOut(agyError, stderr string) bool {
	e := strings.ToLower(agyError)
	s := strings.ToLower(stderr)
	return strings.Contains(e, "authentication failed or timed out") ||
		strings.Contains(s, "authentication required. run 'agy' to log in") ||
		strings.Contains(s, "authentication required. please visit the url to log in")
}

func looksLikeReauthBlob(response string) bool {
	if len(response) >= 500 {
		return false
	}
	lower := strings.ToLower(response)
	for _, phrase := range []string{"authentication required", "authentication timed out", "waiting for authentication"} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func (d *Driver) streamInitModelWarnings(streamInitModel string, logData []byte) (string, []envelope.Warning) {
	resolvedLabel := ResolveObservedLabel(logData)
	var warnings []envelope.Warning
	if streamInitModel != "" && resolvedLabel != "" && !labelNamesModel(resolvedLabel, streamInitModel) {
		msg := fmt.Sprintf("agy stream init model %q disagrees with post-hoc log model %q; retaining post-hoc log identity", streamInitModel, resolvedLabel)
		warnings = append(warnings, envelope.Warning{Code: warningCodeStreamInitModelMismatch, Message: msg})
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", msg)
	}
	if streamInitModel != "" && resolvedLabel == "" {
		msg := fmt.Sprintf("agy did not report which model ran; stream init model %q is additive confirmation only and cannot replace the missing post-hoc log identity", streamInitModel)
		warnings = append(warnings, envelope.Warning{Code: warningCodeStreamInitModelWithoutLog, Message: msg})
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", msg)
	}
	return resolvedLabel, warnings
}

func (d *Driver) attachStreamInitModelWarnings(env *envelope.Envelope, streamInitModel string, logData []byte) *envelope.Envelope {
	_, warnings := d.streamInitModelWarnings(streamInitModel, logData)
	env.Warnings = append(env.Warnings, warnings...)
	return env
}

func (d *Driver) downgradeFrozenAgyHashResult(e *driver.Engagement, env *envelope.Envelope, verifyErr error) *envelope.Envelope {
	if env == nil || verifyErr == nil {
		return env
	}
	msg := "gemini: frozen agy SHA-256 verification failed after the provider run; retaining the captured result and continuation but marking every fence limit not enforced: " + verifyErr.Error()
	var grant fence.Profile
	if e != nil {
		grant = e.Fence
	}
	if !fence.IsComplete(grant) {
		grant = env.Fence
	}
	if !fence.IsComplete(grant) {
		env.Fence = fence.DegenerateProfile()
	} else {
		downgraded := make(fence.Profile, len(fence.AllSlats))
		slats := make([]envelope.FenceSlatDowngrade, 0, len(fence.AllSlats))
		for _, slat := range fence.AllSlats {
			downgraded[slat] = fence.SlatProfile{
				Mode:        grant[slat].Mode,
				Enforcement: fence.Honor,
				HonorReason: fence.ReasonUnmeasured,
				Detail:      fence.Detail(msg),
			}
			slats = append(slats, envelope.FenceSlatDowngrade{
				Slat:      slat,
				Preflight: grant[slat].Enforcement,
				Invoke:    fence.Honor,
			})
		}
		env.Fence = downgraded
		env.FenceBasis = fence.BasisApplied
		env.FenceDowngrade = &envelope.FenceDowngrade{
			Reason: envelope.FenceDowngradeReasonBinaryIdentityChanged,
			Slats:  slats,
		}
	}
	if env.FenceDowngrade == nil {
		env.FenceDowngrade = &envelope.FenceDowngrade{Reason: envelope.FenceDowngradeReasonBinaryIdentityChanged}
	}
	env.Warnings = append(env.Warnings, envelope.Warning{Code: warningCodeFrozenAgyHashChanged, Message: msg})
	fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", msg)
	return env
}

func (d *Driver) envelopeFromAgy(e *driver.Engagement, agyEnv *agyEnvelope, logData []byte, streamInitModel string, startedAt, endedAt time.Time, stderr string, resume *envelope.Continuation) (*envelope.Envelope, error) {
	model := e.ModelRequested
	if model == "" {
		model = DefaultModel
	}

	resolvedLabel, warnings := d.streamInitModelWarnings(streamInitModel, logData)
	withWarnings := func(env *envelope.Envelope) *envelope.Envelope {
		env.Warnings = append(env.Warnings, warnings...)
		return env
	}

	payload, detection := detectSandboxApplyRefusal(agyEnv.Response, agyEnv.Error, stderr)
	if detection == sandboxApplyHard {
		msg := "macOS refused agy's sandbox (nested sandbox_apply: Operation not permitted). Run peer outside any other sandbox"
		ref, werr := blob.Write(d.cfg.BlobRoot, []byte(payload))
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "driver_contract_violation", msg)
		if werr == nil {
			fail.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
		} else {
			fail.Error.Message = fmt.Sprintf("%s; additionally, the offending payload could not be preserved (%v): %s",
				msg, werr, truncate(payload, 2000))
		}
		fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
		return withWarnings(fail), nil
	}
	if detection == sandboxApplySoft {
		warnings = append(warnings, envelope.Warning{
			Code:    warningCodeSandboxApplyPossible,
			Message: "the answer quotes a sandbox error (nested sandbox_apply). agy itself reported none, so the status is unchanged.",
		})
	}

	if agyEnv.Status != "SUCCESS" {
		if len(agyEnv.DeniedActions) > 0 && agyEnv.Response == "" {
			fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusRefused, refusal.CodeProviderRefused,
				fmt.Sprintf("agy denied the requested tool action(s) in headless mode (no prompt available) on a non-SUCCESS status %q: %s", agyEnv.Status, describeDenial(agyEnv)))
			fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
			return withWarnings(fail), nil
		}
		if structured, ok := parseAgyStructuredError(stderr); ok && structured.isContentSafetyRefusal() {
			msg := agyEnv.Error
			if msg == "" {
				msg = fmt.Sprintf("agy status=%q (expected SUCCESS)", agyEnv.Status)
			}
			fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusRefused, refusal.CodeProviderRefused, structured.message(msg))
			if structured.Retryable != nil {
				fail.Error.Retryable = structured.Retryable
			}
			fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
			return withWarnings(fail), nil
		}
		msg, code := agyEnv.Error, "seat_unavailable"
		if agySignedOut(agyEnv.Error, stderr) {
			msg, code = agySignedOutMessage, signin.Code
		} else if msg == "" {
			msg = fmt.Sprintf("agy status=%q (expected SUCCESS)", agyEnv.Status)
		}
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, code, msg)
		fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
		if len(agyEnv.DeniedActions) > 0 {
			fail.Warnings = append(fail.Warnings, envelope.Warning{
				Code: envelope.WarningCodeProviderPartialDenial,
				Message: fmt.Sprintf("agy denied requested tool action(s) in headless mode on a non-SUCCESS status %q that also carried a non-empty response (unmeasured combination): %s",
					agyEnv.Status, describeDenial(agyEnv)),
			})
		}
		return withWarnings(fail), nil
	}

	if resume != nil && resume.ID != nil && *resume.ID != "" && agyEnv.ConversationID != "" && agyEnv.ConversationID != *resume.ID {
		requestedID := *resume.ID
		returnedID := agyEnv.ConversationID
		msg := fmt.Sprintf("agy resume severed: requested conversation_id %q but returned conversation_id %q", requestedID, returnedID)
		if warning := agyNotFoundWarning(stderr); warning != "" {
			msg += fmt.Sprintf("; stderr corroboration: %s", warning)
		}
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "resume_severed", msg)
		fail.Continuation = resumeFloor(resume, "")
		fail.Error.ProviderHandle = &returnedID
		return withWarnings(fail), nil
	}

	if len(agyEnv.DeniedActions) > 0 && agyEnv.Response == "" {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusRefused, refusal.CodeProviderRefused,
			fmt.Sprintf("agy denied the requested tool action(s) in headless mode (no prompt available): %s", describeDenial(agyEnv)))
		fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
		return withWarnings(fail), nil
	}
	if len(agyEnv.DeniedActions) > 0 {
		msg := fmt.Sprintf("agy denied requested tool action(s) in headless mode but still returned a response: %s", describeDenial(agyEnv))
		warnings = append(warnings, envelope.Warning{Code: envelope.WarningCodeProviderPartialDenial, Message: msg})
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", oneline.Text(msg))
	}

	if agyEnv.Response == "" {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "capture_failed",
			"agy reported status SUCCESS but the response field was empty")
		fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
		return withWarnings(fail), nil
	}

	if looksLikeReauthBlob(agyEnv.Response) {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, signin.Code,
			"agy needs re-auth: its OAuth token can't refresh headless (response body is the re-auth prompt, not a review)")
		fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
		return withWarnings(fail), nil
	}

	if agyEnv.Usage.OutputTokens != nil && *agyEnv.Usage.OutputTokens == 0 {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusRefused, refusal.CodeProviderRefused,
			fmt.Sprintf("agy reported SUCCESS with response text but zero output_tokens (safety-filter block, not a generated answer): %s", truncate(agyEnv.Response, 500)))
		if ref, werr := blob.Write(d.cfg.BlobRoot, []byte(agyEnv.Response)); werr == nil {
			fail.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
		}
		fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
		return withWarnings(fail), nil
	}

	var modelInfo envelope.Model
	switch {
	case resolvedLabel == "":
		modelInfo = envelope.UnverifiedModel(model)
		if streamInitModel == "" {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: agy did not report which model ran\n")
		}
	case NormalizeModel(resolvedLabel) == NormalizeModel(model),
		NormalizeModel(streamInitModel) == NormalizeModel(model) && labelNamesModel(resolvedLabel, model):
		o := resolvedLabel
		s := "agy_log_file"
		modelInfo = envelope.Model{Requested: model, Observed: &o, Verification: envelope.Observed, Source: &s}
	default:
		o := resolvedLabel
		s := "agy_log_file"
		modelInfo = envelope.Model{Requested: model, Observed: &o, Verification: envelope.Mismatch, Source: &s}
		if !d.cfg.AllowFallback {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: agy ran %q; %q was requested\n", resolvedLabel, model)
		}
	}

	ref, err := blob.Write(d.cfg.BlobRoot, []byte(agyEnv.Response))
	if err != nil {
		fail := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, "capture_failed",
			fmt.Sprintf("failed to archive response blob: %v", err))
		fail.Continuation = resumeFloor(resume, agyEnv.ConversationID)
		return withWarnings(fail), nil
	}

	continuation := successContinuation(resume, agyEnv.ConversationID)

	usage := envelope.UnreportedUsage()
	if agyEnv.Usage.InputTokens != nil || agyEnv.Usage.OutputTokens != nil || agyEnv.Usage.ThinkingTokens != nil || agyEnv.Usage.CacheReadTokens != nil {
		usage = envelope.Usage{
			Availability: envelope.UsageReported,
			Input:        agyEnv.Usage.InputTokens,
			Output:       agyEnv.Usage.OutputTokens,
			Thinking:     agyEnv.Usage.ThinkingTokens,
			CacheRead:    agyEnv.Usage.CacheReadTokens,
		}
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
		Warnings:  warnings,
		StartedAt: startedAt.Format(time.RFC3339),
		EndedAt:   endedAt.Format(time.RFC3339),
	}
	return env, nil
}

func agyNotFoundWarning(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "warning: ") && strings.Contains(line, " not found") {
			return line
		}
	}
	return ""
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
