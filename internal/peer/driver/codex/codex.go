// Package codex implements the contracts §2.2 Launcher interface for the
// codex seat, extracted from scripts/peer-consult.sh. It is a tier-1
// (process-scoped) driver: Invoke/Resume launch a real `codex` subprocess
// and normalize its output into a contracts §3 envelope on every turn.
//
// An A/B test established a companion (app-server/mcp-server) preference
// over the legacy `codex exec --json` path. This package implements the
// `codex exec --json` fallback only — the real, working path — and leaves
// the companion path as a documented follow-up (see the driver's doc
// comment on Driver.Invoke); companion vs. exec is a transport choice
// behind the same Launcher interface, not a contract change.
package codex

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/driver/standins"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/sitepipe"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

// Config configures a Driver instance. All fields have working zero-value
// defaults except Runner, which defaults to ExecRunner{} when nil.
type Config struct {
	Runner Runner
	// CodexHome is where `codex` writes session rollouts, default $HOME/.codex
	// (or $CODEX_HOME). Used to resolve the observed model.
	CodexHome string
	// BlobRoot is the content-addressed store root for captured responses.
	BlobRoot string
	// ReasoningEffort is the codex `model_reasoning_effort` config value.
	// xhigh matches peer-consult.sh's documented default.
	ReasoningEffort string
	// Stderr receives driver diagnostics (deprecation warnings, subprocess
	// stderr). Defaults to os.Stderr.
	Stderr io.Writer
	// Getenv is injected for testability; defaults to os.Getenv.
	Getenv func(string) string
	// WorkspaceWrite selects the hire-shaped ceiling and invocation: fs is
	// enforced at "worktree" (codex exec --sandbox workspace-write, cwd set
	// to Engagement.Workdir) instead of ask's "readonly". False (the
	// zero-value default) keeps every existing `ask` behavior unchanged.
	WorkspaceWrite bool
	// Hidden lists the files the seat may not read; nil hides none.
	Hidden hidden.Source
	// ProviderPidCallback is a nil-safe spawn-time pid sink, called at most
	// once per Invoke with the spawned `codex` subprocess's pid. Set
	// post-construction via SetProviderPidCallback, mirroring
	// TelemetryEmitter's chicken-and-egg rationale below — the caller needs
	// a Handle that does not exist until after the launcher is built.
	ProviderPidCallback func(pid int)
	// TelemetryEmitter is the mid-run telemetry sink. nil (the zero-value
	// default) is exactly today's behaviour: Invoke never constructs a
	// *provstream.Tap, so the Runner gets a nil tap and takes the legacy
	// path — see runner.go's Runner.Run doc comment. When non-nil, Invoke
	// builds a fresh Tap per call (keyed on e.EngagementID, only known
	// inside Invoke — the launcher itself is built before the engagement id
	// is minted, so the Tap cannot be constructed by the caller ahead of
	// time; this is a deliberate deviation from spec §3c Option C2's
	// "caller constructs the tap" phrasing, kept functionally equivalent
	// via TelemetryCoverage() below). Set by internal/peer/engage/ask.go
	// for `ask`; `hire` is a deliberate follow-up.
	TelemetryEmitter provstream.Emitter
	// Environ returns the base environment the secrets allowlist (env.go)
	// filters before every spawn. Defaults to os.Environ. Injected for
	// testability, mirroring the gemini driver's equivalent Config.Environ.
	Environ func() []string

	// VersionProbe returns the raw `codex --version` output, or "" when it
	// cannot be obtained. Defaults to DetectCodexVersion. Fence() uses it
	// only to disclose drift from codexVersionMeasured.
	VersionProbe func() string
	// SignInProbe overrides the zero-quota, scoped `codex login status` probe.
	// It exists for hermetic tests; nil always runs the production probe.
	SignInProbe driver.SignInProbe
}

// Driver is the codex Launcher.
type Driver struct {
	driver.KeptCopy
	cfg               Config
	lastCoverage      provstream.Coverage
	lastSeatIdentity  driver.SeatIdentity
	lastSeatVersion   string
	untested          string
	companyPolicy     string
	checkNote         string
	lastSeatPath      string
	lastFenceSeatSHA  string
	lastFenceSeatErr  error
	fenceSeatRecorded bool
	platform          string
	limitReads        bool
	limitSecrets      bool
	ownFence          bool
	policyStopped     bool
	settings          string
	toolServers       string
	request           fence.Request
	projectReads      bool
	web               bool
	sites             []string
	helper            *sitepipe.Job
	hookArgs          []string
	siteLog           func(siteproxy.Event)
	jobReads          bool
	workspaceTmpEnv   workspaceTmpEnvBuilder
	spawnEnvFinalizer driver.SpawnEnvFinalizer
	startSplit        func(context.Context, *Driver, launchPlan) (launch, error)
	checkJob          func(context.Context, *Driver, launchPlan) error
	moreToTry         func(fenced bool) string
}

type workspaceTmpPlan struct {
	dir        string
	goBuildDir string
	goTmpDir   string
}

type workspaceTmpEnvBuilder func(worktree string, env []string) (workspaceTmpPlan, []string)

// TelemetryCoverage returns the parse-coverage summary from the most
// recent Invoke call (zero value if telemetry was never enabled or Invoke
// was never called). engage/ask.go type-asserts for this optional
// interface after calling launcher.Invoke, per spec ruling B3 — merged
// into engagement_captured.data.parse_coverage.
func (d *Driver) TelemetryCoverage() provstream.Coverage { return d.lastCoverage }

// EnableTelemetry turns on mid-run telemetry for every subsequent Invoke
// call on this Driver instance. This is how engage/ask.go reaches a
// Driver that askseat.ResolveLauncher already constructed and handed back
// as an opaque driver.Launcher — engagement_id (which the Tap needs) is
// not minted until inside engage.Ask, strictly AFTER the launcher exists
// (spec §3c's chicken-and-egg — see Config.TelemetryEmitter's doc
// comment), so this cannot be passed at construction time. Callers
// type-assert for this optional interface; a launcher that doesn't
// implement it (the claude seat, for example) simply stays dark on
// telemetry.
func (d *Driver) EnableTelemetry(e provstream.Emitter) { d.cfg.TelemetryEmitter = e }

// SetVersionProbe replaces Fence's version probe for this Driver instance.
// It is primarily an integration-test seam for callers that resolve an
// opaque Launcher before they can configure its dependencies. Passing nil
// restores the production probe.
func (d *Driver) SetVersionProbe(probe func() string) { d.cfg.VersionProbe = probe }

// SetSignInProbe overrides the zero-quota sign-in probe. Nil restores the
// production probe; it is intended for hermetic tests of an outer workflow.
func (d *Driver) SetSignInProbe(probe driver.SignInProbe) { d.cfg.SignInProbe = probe }

// SetProviderPidCallback implements the engage package's optional
// providerPidReceiver interface: every subsequent Invoke passes cb straight
// to the Runner, which calls it once with the spawned subprocess's pid.
func (d *Driver) SetProviderPidCallback(cb func(pid int)) { d.cfg.ProviderPidCallback = cb }

// New builds a codex Driver, filling in zero-value defaults.
func New(cfg Config) *Driver {
	if cfg.Runner == nil {
		cfg.Runner = ExecRunner{}
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	if cfg.Environ == nil {
		cfg.Environ = os.Environ
	}
	if cfg.CodexHome == "" {
		if h := cfg.Getenv("CODEX_HOME"); h != "" {
			cfg.CodexHome = h
		} else {
			cfg.CodexHome = filepath.Join(homeFromEnv(cfg.Environ()), ".codex")
		}
	}
	if cfg.BlobRoot == "" {
		cfg.BlobRoot = stateroot.Path("blobs")
	}
	if cfg.ReasoningEffort == "" {
		cfg.ReasoningEffort = DefaultEffort
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	d := &Driver{cfg: cfg, companyPolicy: companyPolicyFile, workspaceTmpEnv: prepareWorkspaceTmpEnv, spawnEnvFinalizer: driver.FinalizeSpawnEnv, startSplit: startSplit, settings: managedFolder()}
	if _, real := cfg.Runner.(ExecRunner); real && !standins.Only {
		d.checkJob = checkJob
	}
	return d
}

var _ driver.Launcher = (*Driver)(nil)

func (d *Driver) Seat() driver.SeatID { return "codex" }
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
	d.lastSeatIdentity = driver.IdentityForResolvedExecutable(resolved, version, codexAuthSource(env), d.Tier())
}

func (d *Driver) recordPinnedSeatIdentity(pinned driver.PinnedExecutable, env []string) {
	version := ""
	if pinned.Source() == d.lastSeatPath {
		version = d.lastSeatVersion
	}
	d.lastSeatIdentity = driver.IdentityForSHA256(pinned.SHA256(), version, codexAuthSource(env), d.Tier())
}

func (d *Driver) recordFenceSeatIdentity(resolved string, resolutionErr error, env []string) {
	d.fenceSeatRecorded = true
	d.lastFenceSeatErr = resolutionErr
	d.lastSeatPath = resolved
	d.lastSeatIdentity = driver.IdentityForResolvedExecutable(resolved, d.lastSeatVersion, codexAuthSource(env), d.Tier())
	d.lastFenceSeatSHA = ""
	if d.lastSeatIdentity.SHA256 != nil {
		d.lastFenceSeatSHA = *d.lastSeatIdentity.SHA256
	}
}

func (d *Driver) verifyFencePinnedIdentity(pinned driver.PinnedExecutable) error {
	if !d.fenceSeatRecorded {
		return nil
	}
	if d.lastFenceSeatErr != nil {
		return &driver.SeatBinaryError{Seat: string(d.Seat()), Reason: driver.SeatBinaryChanged,
			Err: fmt.Errorf("Fence-time executable identity is unavailable: %w", d.lastFenceSeatErr)}
	}
	if d.lastSeatPath == "" {
		return &driver.SeatBinaryError{Seat: string(d.Seat()), Reason: driver.SeatBinaryChanged,
			Err: errors.New("Fence-time executable identity is unavailable")}
	}
	return driver.VerifyPinnedSeatIdentity(string(d.Seat()), pinned.Source(), pinned.SHA256(), d.lastSeatPath, d.lastFenceSeatSHA)
}

func codexAuthSource(_ []string) string {
	return "codex_home_login"
}

var protectedWorkspaceRoots = []string{".git/", ".agents/", ".codex/"}

func fenceAdvisoryText() string {
	return fmt.Sprintf(`FENCE ADVISORY — codex sandbox write restrictions.

Your sandbox (codex exec --sandbox workspace-write) refuses writes to these
workspace-root-relative paths, regardless of what this tool passes:
%s
This is codex's own sandbox rule, not a bug in this repo. Writes outside
your working directory are also denied, including $HOME. The Go build cache is inside your worktree at .peer-tmp/go-build.
Go temporary files are inside your worktree at .peer-tmp/go-tmp. The first go test can be slow because the build cache starts cold.

A write failure with EPERM / "Operation not permitted" under those paths
is the fence, not a regression. Do NOT edit, skip, or delete a test in
order to make a fence denial go away. Instead, report the denial and the
count of tests it blocked, and treat the rest of the suite's result as the
floor. The rest of your worktree is writable, and $TMPDIR points inside it
(.peer-tmp/); /tmp itself is not writable. Peer stages and commits every file you leave in the worktree when the lane exits; .git writes are denied by design, so do not run git add.
Tests that read the git index, such as internal/snapshot's inventory gate, see new source files as untracked.
Report them; do not edit the inventory to fake it.

Shells that ignore TMPDIR for here-documents are covered for zsh via
TMPPREFIX. On macOS, Apple's /bin/bash and /bin/sh 3.2 still write heredoc
temp files to /tmp, which is denied, so there use zsh, printf, or a file
under $TMPDIR instead of a heredoc in /bin/sh scripts.

`, strings.Join(protectedWorkspaceRootsBulleted(), "\n"))
}

func protectedWorkspaceRootsBulleted() []string {
	lines := make([]string, len(protectedWorkspaceRoots))
	for i, p := range protectedWorkspaceRoots {
		lines[i] = "  - " + p
	}
	return lines
}

// Never pass --sandbox with a permission profile: codex then ignores the profile (docs/adr/0019).
func (d *Driver) sandboxArgs(sandbox string, job jobReads) (flags, config []string, err error) {
	if d.split() {
		config, err = d.splitArgs(job.dir)
		return []string{"--sandbox", "danger-full-access"}, config, err
	}
	if d.limitReads && !d.CanLimitReads() {
		return nil, nil, fmt.Errorf("codex: reads cannot be limited on %s", d.targetPlatform())
	}
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return nil, nil, fmt.Errorf("codex: list the files to hide: %w", err)
	}
	files = files.With(job.closed)
	if d.targetPlatform() != "windows" {
		if files.Paths, err = plainNames(files.Paths, cmp.Or(d.cfg.Getenv("HOME"), userHomeDir()), job.dir); err != nil {
			return nil, nil, err
		}
	}
	if d.limitReads {
		config, err = d.limitedProfileArgs(sandbox == "workspace-write", job, files)
		return nil, append(config, windowsSandboxArgs(d.platform)...), err
	}
	return nil, append(d.profileArgs(sandbox == "workspace-write", files.Covered().Paths), windowsSandboxArgs(d.platform)...), nil
}

func plainNames(paths []string, keep ...string) ([]string, error) {
	out := slices.Clone(paths)
	misread := func(path string) bool { return strings.ContainsAny(path, "*?[]") || !utf8.ValidString(path) }
	for i, path := range out {
		if !misread(path) {
			continue
		}
		at := filepath.Dir(path)
		for misread(at) {
			at = filepath.Dir(at)
		}
		if slices.ContainsFunc(keep, func(dir string) bool { return dir != "" && (hidden.Files{Paths: []string{at}}).Holds(dir) != "" }) {
			return nil, fmt.Errorf("codex: %q can't be hidden from Codex, because Codex reads its name as a pattern; rename it, move it into a folder of its own, or list it under hidden.open in policy.yaml", path)
		}
		out[i] = at
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (d *Driver) profileArgs(workspaceWrite bool, hide []string) []string {
	extends, rules := ":read-only", []string{}
	if workspaceWrite {
		extends = ":workspace"
		if d.targetPlatform() != "windows" {
			rules = append(rules, `":slash_tmp"="read"`)
		}
	}
	for _, p := range hide {
		rules = append(rules, strconv.Quote(p)+`="deny"`)
	}
	return d.namedProfile(fmt.Sprintf("extends=%q,", extends), rules)
}

func (d *Driver) namedProfile(extends string, rules []string) []string {
	network, flags := d.networkArgs()
	return append([]string{
		"-c", `default_permissions="peer"`,
		"-c", fmt.Sprintf(`permissions.peer={%sfilesystem={%s},network=%s}`, extends, strings.Join(rules, ","), network),
	}, flags...)
}

// HidesFiles implements hidden.Hider.
func (d *Driver) HidesFiles() bool { return true }

func (d *Driver) HidesWithMounts() bool { return d.targetPlatform() == "linux" }

const webSearchOmitFlag = `web_search="disabled"`

const appsOmitFlag = "features.apps=false"

var extraToolOmitFlags = []string{
	"features.image_generation=false",
	"features.plugins=false",
	"features.tool_suggest=false",
	"features.remote_plugin=false",
	"features.skill_mcp_dependency_install=false",
}

func toolOmissionArgs() []string { return toolArgs(webSearchOmitFlag) }

func toolArgs(webSearch string) []string {
	args := []string{"-c", webSearch, "-c", appsOmitFlag}
	for _, f := range extraToolOmitFlags {
		args = append(args, "-c", f)
	}
	return args
}

func seatContextArgs() []string {
	return []string{"-c", "project_doc_max_bytes=0", "-c", "project_root_markers=[]"}
}

func startupFileArgs() []string {
	return []string{
		"-c", "allow_login_shell=false",
		"-c", "features.shell_snapshot=false",
		"-c", `shell_environment_policy.set.ZDOTDIR="/dev/null"`,
		"-c", `shell_environment_policy.set.SHLVL="1"`,
	}
}

const setVariable = "shell_environment_policy.set."

func (d *Driver) commandArgs(limits, caller []string) []string {
	args := startupFileArgs()
	for _, kv := range caller {
		name, value, _ := strings.Cut(kv, "=")
		args = append(args, "-c", setVariable+name+"="+strconv.Quote(value))
	}
	names := slices.Concat(secretsAllowlist, envallow.PlatformNames)
	for _, arg := range slices.Concat(args, limits) {
		if name, ok := strings.CutPrefix(arg, setVariable); ok {
			names = append(names, name)
		}
	}
	if d.split() {
		names = append(names, d.splitVariables("", "")...)
	}
	for i, name := range names {
		name, _, _ = strings.Cut(name, "=")
		names[i] = strconv.Quote(name)
	}
	return append(args, "-c", "shell_environment_policy.include_only=["+strings.Join(names, ",")+"]")
}

func windowsSandboxArgs(platform string) []string {
	if seatWindowsSandbox(platform) == "" {
		return nil
	}
	return []string{"-c", fmt.Sprintf("windows.sandbox=%q", windowsMeasuredMode)}
}

func seatWindowsSandbox(platform string) string {
	if platform == "" {
		platform = runtime.GOOS
	}
	if platform != "windows" {
		return ""
	}
	return windowsMeasuredMode
}

const workspaceTmpDirName = ".peer-tmp"

func prepareWorkspaceTmpEnv(worktree string, env []string) (workspaceTmpPlan, []string) {
	dir := filepath.Join(worktree, workspaceTmpDirName)
	goBuildDir := filepath.Join(dir, "go-build")
	goTmpDir := filepath.Join(dir, "go-tmp")
	tmpVars := []string{"TMPDIR"}
	if runtime.GOOS == "windows" {
		tmpVars = append(tmpVars, "TEMP", "TMP")
	}
	vars := append(slices.Clone(tmpVars), "GOCACHE", "GOTMPDIR", "TMPPREFIX")
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		for _, v := range vars {
			if strings.EqualFold(name, v) {
				return true
			}
		}
		return false
	})
	for _, v := range tmpVars {
		out = append(out, v+"="+dir)
	}
	out = append(out, "TMPPREFIX="+filepath.Join(dir, "zsh"), "GOCACHE="+goBuildDir, "GOTMPDIR="+goTmpDir)
	return workspaceTmpPlan{dir: dir, goBuildDir: goBuildDir, goTmpDir: goTmpDir}, out
}

func createWorkspaceTmp(plan workspaceTmpPlan) (func(), error) {
	worktree := filepath.Dir(plan.dir)
	for _, sub := range []string{"go-build", "go-tmp"} {
		if err := seatfile.MkdirAll(worktree, filepath.Join(workspaceTmpDirName, sub), 0o700); err != nil {
			return nil, fmt.Errorf("codex: create workspace temporary directory: %w", err)
		}
	}
	seatfile.ExcludeFromGit(worktree, "/"+workspaceTmpDirName+"/", "peer: codex seat TMPDIR")
	return func() { _ = os.RemoveAll(plan.dir) }, nil
}

const ignoreUserConfigFlag = "--ignore-user-config"

// Fence reports what this driver actually wires into the `codex exec`
// invocation below — never an aspirational profile (contracts §2.2).
//
// The six slats below come from deriveCodexCeiling (ceiling.go), whose doc
// comment gives each claim's evidence class and platform gate.
//
// Both permission profiles (profileArgs, above) switch the network off, and
// codex reads them in place of config.toml's ambient [sandbox_workspace_write]
// table, so fs and net are ENFORCED on both the ask and hire ceilings.
//
// secrets is ENFORCED at deny, paralleling the gemini driver's equivalent
// construction: Invoke does not let cmd.Env default to a full os.Environ()
// passthrough. env.go's Env() builds the subprocess environment from an
// explicit allowlist of variable NAMES (PATH, HOME, CODEX_HOME, TMPDIR,
// GOCACHE, GOTMPDIR, TERM, LANG/LC_*; TMPPREFIX is allowlisted but only ever
// driver-authored, never passed through), dropping everything else — API keys, OAuth tokens,
// SSH_AUTH_SOCK, cloud credentials included. Fence() rehearses that same
// construction against the live environment before claiming Enforced
// (envRehearsal, below) and verifyEnvAllowlist re-checks the actual slice
// Invoke hands exec.Command at spawn. GOCACHE and GOTMPDIR are always dropped
// from the parent environment; workspace-write reauthors them as worktree
// paths after the first check. The two checks fail differently, on
// purpose, because they run at different moments with different things to
// lose: at Fence()-time (envRehearsal) a failure degrades ONLY this slat to
// Honor with the reason attached — there is no spawn to stop yet, so the
// most honest thing Fence() can do is claim less; at Invoke-time the same
// failure instead REFUSES TO SPAWN (driver_contract_violation, below) —
// there, a leak is one exec.Command call away, and failing closed beats
// running anyway on a claim that was just found to be false. Either way the
// other four slats' claims rest on unrelated kernel-sandbox evidence and
// are not touched by an env-construction failure.
//
// services is ENFORCED at deny (TCP-scoped): the same network switch that
// closes outbound network also structurally denies outbound TCP to any
// local port, including loopback (measured: `nc -z 127.0.0.1 <port>` against
// a live local listener refused under both
// workspace-write+network_access=false and read-only, succeeded under
// workspace-write+network_access=true). AF_UNIX sockets are also measured
// default-deny under the same Seatbelt bit.
//
// ledger is ENFORCED at none for asks, inferred from the same TCP denial: a
// sandboxed seat can run bd but cannot reach its server. It is BROKERED for
// hires, where the harvest step in hire.go applies the seat's intent file.
func (d *Driver) Fence(req fence.Request) (fence.Profile, error) {
	d.request = req
	path := d.Command("codex", d.cfg.Getenv)
	resolved := ""
	native, resolutionErr := driver.ResolveCodexSeatExecutable(path, d.cfg.Runner)
	if resolutionErr == nil {
		resolved = native.Path
	}
	probe := d.cfg.VersionProbe
	if probe == nil {
		probe = func() string { return detectCodexVersionAt(resolved) }
	}
	raw := probe()
	version := CheckCodexVersionFor(raw, d.targetPlatform())
	d.lastSeatVersion = version.Installed
	d.untested = untestedVersionWarning(version.Installed, d.targetPlatform())
	d.recordFenceSeatIdentity(resolved, resolutionErr, Env(d.cfg.Environ()))
	mode := windowsModeForVersion(d.platform, raw)
	if d.checksJobs() {
		mode = seatWindowsSandbox(d.platform)
	}
	ceiling := deriveCodexCeilingMode(d.platform, d.cfg.WorkspaceWrite, d.envRehearsal(), mode)
	d.claimShellOff(ceiling)
	if d.split() {
		d.untested = ""
		d.claimSplit(ceiling)
	}
	if d.checksJobs() && d.untested != "" {
		d.untested, ceiling = "", driver.NoteCheckedVersion(ceiling, "codex", version.Installed, version.Measured)
	} else {
		ceiling = discloseCodexVersion(ceiling, version)
	}
	holder := "codex's OS sandbox"
	if d.split() {
		holder = "peer's own sandbox"
	}
	d.cfg.Hidden.Claim(ceiling, d.HidesFiles(), holder+" refuses the read")
	return d.grant(req, ceiling)
}

func (d *Driver) envRehearsal() envVerdict {
	environ := d.cfg.Environ
	if environ == nil {
		environ = os.Environ
	}
	return verifyEnvAllowlistForPlatform(signin.BrowserNoopEnv(Env(environ()), d.targetPlatform()), d.targetPlatform())
}

func (d *Driver) targetPlatform() string {
	if d.platform != "" {
		return d.platform
	}
	return runtime.GOOS
}

var _ driver.FenceAdvisor = (*Driver)(nil)

// FenceAdvisory implements driver.FenceAdvisor: it is the text
// engage.hireOneVoice prepends to the brief so the seat is TOLD what its
// own sandbox will refuse to write, rather than left to infer a denial it
// cannot structurally distinguish from a regression. Only the
// WorkspaceWrite ceiling has a per-path list to advise on — the read-only
// (ask) path denies every write, and needs no path vocabulary to explain
// that.
func (d *Driver) FenceAdvisory(req fence.Request) string {
	if !d.cfg.WorkspaceWrite {
		return ""
	}
	return fenceAdvisoryText()
}

// Capture is not separately used by this driver's Invoke (which captures
// inline), but is implemented to satisfy driver.Driver for a raw stream
// captured by some other caller (e.g. replaying an archived companion log).
func (d *Driver) Capture(_ context.Context, raw io.Reader, e *driver.Engagement) (*envelope.Envelope, error) {
	data, err := io.ReadAll(raw)
	if err != nil {
		return nil, fmt.Errorf("codex: read raw stream: %w", err)
	}
	res := parseJSONLEvents(data)
	return d.buildEnvelope(e, res, nil)
}

// ResumeUnsupported reports whether this driver must refuse a recorded
// continuation before nudge reserves a turn. Codex `exec resume` is a real
// provider operation, so it is deliberately false: Nudge may admit the turn
// and call Resume below.
func (d *Driver) ResumeUnsupported() bool { return false }

// LaunchReach implements driver.ReachReporter. Codex opens files with commands.
func (d *Driver) LaunchReach() driver.LaunchReach {
	return driver.LaunchReach{WritesWorkdir: d.cfg.WorkspaceWrite, RunsCommands: !d.shellOff(), OpensNoFiles: d.shellOff()}
}

var _ driver.ResumeIncapable = (*Driver)(nil)
var _ driver.SignInPreflighter = (*Driver)(nil)

var codexWSLInfo = wsl.Current

var scrubWSLInteropEnvFn = scrubWSLInteropEnv

func (d *Driver) spawnEnv(base []string) []string {
	env := signin.BrowserNoopEnv(ScopedEnv(base, d.cfg.CodexHome), d.targetPlatform())
	if d.limitReads && d.targetPlatform() == "windows" {
		env = jobplaces.DirectPath(env)
	}
	return scrubWSLInteropEnvFn(env)
}

func scrubWSLInteropEnv(env []string) []string {
	return wsl.StripInteropEnv(env, codexWSLInfo().Detected)
}

// PreflightSignIn asks Codex for local login state without using a model verb.
func (d *Driver) PreflightSignIn(ctx context.Context, e *driver.Engagement) error {
	if d.cfg.SignInProbe != nil {
		return d.cfg.SignInProbe(ctx, e)
	}
	program := driver.RealCommand(d.Command("codex", d.cfg.Getenv))
	if program == "" {
		return nil // The job is refused next, with the way out.
	}
	probeCtx, cancel := context.WithTimeout(ctx, driver.SignInCheckTimeout)
	defer cancel()
	var stderr bytes.Buffer
	output, err := d.cfg.Runner.Run(probeCtx, program, []string{"login", "status"},
		envallow.ProbeDir(program), d.spawnEnv(d.cfg.Environ()), &stderr, nil, nil)
	status := strings.TrimSpace(string(append(output, stderr.Bytes()...)))
	if err == nil && status == "Logged in using ChatGPT" {
		return nil
	}
	if status == "Not logged in" {
		return &driver.SignInError{Seat: d.Seat(), Code: driver.SignInNotSignedIn, Message: "codex is not signed in; run `codex login` before retrying"}
	}
	return driver.SignInCheckFailure(probeCtx, d.Seat(), err, &driver.SignInError{Seat: d.Seat(), Code: driver.SignInContract, Message: driver.StatusUnreadable("codex login status", err)})
}

func (d *Driver) resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	startedAt := time.Now().UTC()
	model := e.ModelRequested
	if model == "" {
		model = DefaultModel
	}
	effort := e.EffortRequested
	if effort == "" {
		effort = d.cfg.ReasoningEffort
	}
	if e.Continuation == nil || e.Continuation.Kind != "thread" || e.Continuation.ID == nil || *e.Continuation.ID == "" {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(),
			envelope.StatusError, "driver_contract_violation",
			"codex: Resume called with no prior thread continuation on the engagement")
	}

	threadID := *e.Continuation.ID
	resumeContinuation := envelope.Continuation{Kind: "thread", ID: &threadID, Scope: envelope.ScopeAnySession}
	resumeFailure := func(code, message string) (*envelope.Envelope, error) {
		env, err := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, code, message)
		env.Continuation = resumeContinuation
		return env, err
	}

	var dir string
	sandbox := "read-only"
	if d.cfg.WorkspaceWrite {
		if e.Workdir != nil && *e.Workdir != "" {
			dir = *e.Workdir
		}
		if dir == "" {
			return resumeFailure("driver_contract_violation", "codex: WorkspaceWrite driver resumed with no Engagement.Workdir — refusing to run workspace-write with an unpinned cwd")
		}
		sandbox = "workspace-write"
	}

	if d.limitReads && dir == "" {
		if e.Workdir == nil || *e.Workdir == "" {
			return resumeFailure("driver_contract_violation", "codex: a read-limited ask has no folder of its own")
		}
		dir = *e.Workdir
	}
	name := d.Command("codex", d.cfg.Getenv)
	pinned, pinErr := driver.PinCodexSeatExecutable(name, d.cfg.Runner)
	if pinErr != nil {
		return resumeFailure("seat_unavailable", pinErr.Error())
	}
	defer func() {
		if err := pinned.Close(); err != nil {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: codex pinned executable cleanup: %v\n", err)
		}
	}()
	closeHelper, err := d.openHelper(ctx, pinned.SHA256())
	if err != nil {
		return resumeFailure("driver_contract_violation", err.Error())
	}
	defer closeHelper()
	sandboxFlags, limitArgs, err := d.sandboxArgs(sandbox, jobReads{dir: dir, base: e.BaseCommit, also: e.ReadAlso, closed: e.CloseAlso, program: pinned.Path(), project: e.Project})
	if err != nil {
		return resumeFailure("driver_contract_violation", err.Error())
	}
	args := append([]string{"exec"}, sandboxFlags...)
	args = append(args,
		"resume", threadID,
		"--skip-git-repo-check",
		"--strict-config",
		ignoreUserConfigFlag,
		"--model", model,
		"--json",
		"-c", fmt.Sprintf("model_reasoning_effort=%q", effort),
		"-c", "features.memories=false",
	)
	args = append(args, seatContextArgs()...)
	args = append(args, d.commandArgs(limitArgs, e.Caller.Env())...)
	args = append(args, limitArgs...)
	args = append(args, d.toolArgs()...)
	runner, args := passPrompt(d.cfg.Runner, args, msg)

	var tap *provstream.Tap
	stopUsagePoll := func() {}
	if d.cfg.TelemetryEmitter != nil || e.FirstOutput != nil {
		mapper := newTelemetryMapper(e.EngagementID, d.cfg.BlobRoot)
		mapper.setTurn(e.Turn)
		tap = provstream.New(ctx, mapper, d.cfg.TelemetryEmitter, e.EngagementID, "codex",
			provstream.StallConfig{Timeout: provstream.ResolveStallTimeout(d.cfg.Getenv)})
		tap.SetFirstOutputCallback(e.FirstOutput)
		stopUsagePoll = startRolloutUsagePoll(ctx, d.cfg.TelemetryEmitter, d.cfg.CodexHome, e.EngagementID, e.Turn, threadID,
			ResolveRolloutUsagePollInterval(d.cfg.Getenv), mapper.observedThreadID)
	}

	managerSource := d.cfg.Environ()
	spawnEnv := d.spawnEnv(managerSource)
	if v := verifyEnvAllowlistForPlatform(spawnEnv, d.targetPlatform()); !v.OK {
		return resumeFailure("driver_contract_violation", fmt.Sprintf("codex: refusing to spawn with a secrets-allowlist violation: %s", v.Reason))
	}
	var tmpPlan workspaceTmpPlan
	if sandbox == "workspace-write" {
		tmpPlan, spawnEnv = d.workspaceTmpEnv(dir, spawnEnv)
	}
	if v := verifyEnvAllowlistForPlatform(spawnEnv, d.targetPlatform()); !v.OK {
		return resumeFailure("driver_contract_violation", fmt.Sprintf("codex: refusing to spawn with a secrets-allowlist violation: %s", v.Reason))
	}
	if sandbox == "workspace-write" {
		cleanup, err := createWorkspaceTmp(tmpPlan)
		if err != nil {
			return resumeFailure("driver_contract_violation", err.Error())
		}
		defer cleanup()
	}
	spawnEnv = pinned.SpawnEnv(spawnEnv, managerSource)
	if v := verifyEnvAllowlistForPlatform(spawnEnv, d.targetPlatform()); !v.OK {
		return resumeFailure("driver_contract_violation", fmt.Sprintf("codex: refusing to spawn with a secrets-allowlist violation: %s", v.Reason))
	}
	guardedEnv, err := d.spawnEnvFinalizer(d.Seat(), spawnEnv)
	if err != nil {
		failure, _ := resumeFailure("driver_contract_violation", err.Error())
		return failure, err
	}
	run, err := d.prepareLaunch(ctx, launchPlan{model: model, program: pinned.Path(), source: pinned.Source(), sha: pinned.InstallSHA256(), followUp: true, args: args, env: driver.WithCaller(guardedEnv, e), job: jobReads{dir: dir, base: e.BaseCommit, also: e.ReadAlso, closed: e.CloseAlso, project: e.Project}, write: d.cfg.WorkspaceWrite})
	if err != nil {
		failure, failErr := resumeFailure("driver_contract_violation", err.Error())
		return driver.MarkCheckFailed(failure, err), failErr
	}
	defer d.FinishKeeping()
	defer run.stop()
	if err := d.verifyFencePinnedIdentity(pinned); err != nil {
		return resumeFailure("seat_unavailable", err.Error())
	}
	d.recordPinnedSeatIdentity(pinned, run.env)
	var stderrBuf bytes.Buffer
	runCtx, started := d.helper.Watch(ctx, d.cfg.ProviderPidCallback)
	stdout, runErr := runner.Run(runCtx, run.path, run.args, dir, run.env, &stderrBuf, tap, started)
	runErr = sitepipe.Reason(runCtx, runErr)
	endedAt := time.Now().UTC()
	stopUsagePoll()
	if tap != nil {
		tap.Close()
		d.lastCoverage = tap.Coverage()
	}
	env, err := d.finishInvocation(e, model, startedAt, endedAt, stdout, runErr, &stderrBuf, &resumeContinuation)
	env = driver.DowngradeBinaryIdentityFence(e, env, string(d.Seat()), pinned.Verify())
	d.recordMissedSites(env, stdout)
	tellOutput(e, stdout)
	d.archiveFailureLog(env, stderrBuf.Bytes())
	return env, err
}

type turnResult struct {
	responseParts []string
	threadID      string
	usage         *envelope.Usage
	sawTurnStart  bool
	failure       string
}

func (r turnResult) modelAdvice(followUp bool) string {
	if !strings.Contains(r.failure, "model is not supported when using Codex") {
		return ""
	}
	if followUp {
		return "\nA follow-up keeps the model its conversation started with, so start a new job. peer's default model is " + DefaultModel + "."
	}
	return "\nChoose another model with `--model` or PEER_MODEL_CODEX. `codex debug models` lists the ones Codex offers."
}

func failureDetail(runErr error, res turnResult, stderr *bytes.Buffer) string {
	if res.failure == "" {
		return fmt.Sprintf("codex exec failed: %v; stderr: %s", runErr, truncate(stderr.String(), 2000))
	}
	detail := fmt.Sprintf("codex exec failed: %v; provider: %s", runErr, truncate(res.failure, 2000))
	if s := strings.TrimSpace(stderr.String()); s != "" {
		detail += fmt.Sprintf("; stderr: %s", truncate(s, 500))
	}
	return detail
}

func parseJSONLEvents(data []byte) turnResult {
	var res turnResult
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var head struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &head); err != nil {
			continue
		}
		switch head.Type {
		case "thread.started":
			var e struct {
				ThreadID string `json:"thread_id"`
			}
			if json.Unmarshal([]byte(line), &e) == nil {
				res.threadID = e.ThreadID
			}
		case "turn.started":
			res.sawTurnStart = true
		case "error":
			var e struct {
				Message string `json:"message"`
			}
			if json.Unmarshal([]byte(line), &e) == nil && e.Message != "" && res.failure == "" {
				res.failure = e.Message
			}
		case "turn.failed":
			var e struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal([]byte(line), &e) == nil && e.Error.Message != "" {
				res.failure = e.Error.Message
			}
		case "item.completed":
			var e struct {
				Item struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Message  string `json:"message"`
					Severity string `json:"severity"`
				} `json:"item"`
			}
			if json.Unmarshal([]byte(line), &e) == nil {
				switch {
				case e.Item.Type == "agent_message" && e.Item.Text != "":
					res.responseParts = append(res.responseParts, e.Item.Text)
				case e.Item.Type == "error" && e.Item.Severity != "warning" && !(e.Item.Severity == "" && strings.HasPrefix(e.Item.Message, deprecatedSearch)) && e.Item.Message != "" && res.failure == "":
					res.failure = e.Item.Message
				}
			}
		case "turn.completed":
			var e struct {
				Usage struct {
					InputTokens           *int64 `json:"input_tokens"`
					CachedInputTokens     *int64 `json:"cached_input_tokens"`
					CacheWriteInputTokens *int64 `json:"cache_write_input_tokens"`
					OutputTokens          *int64 `json:"output_tokens"`
					ReasoningOutputTokens *int64 `json:"reasoning_output_tokens"`
				} `json:"usage"`
			}
			if json.Unmarshal([]byte(line), &e) == nil {
				u := envelope.Usage{
					Availability: envelope.UsageReported,
					Input:        e.Usage.InputTokens,
					Output:       e.Usage.OutputTokens,
					Thinking:     e.Usage.ReasoningOutputTokens,
					CacheRead:    e.Usage.CachedInputTokens,
					CacheWrite:   e.Usage.CacheWriteInputTokens,
				}
				res.usage = &u
			}
		}
	}
	return res
}

func (d *Driver) invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	startedAt := time.Now().UTC()
	model := e.ModelRequested
	if model == "" {
		model = DefaultModel
	}
	effort := e.EffortRequested
	if effort == "" {
		effort = d.cfg.ReasoningEffort
	}

	sandbox := "read-only"
	var dir string
	if d.cfg.WorkspaceWrite {
		if e.Workdir == nil || *e.Workdir == "" {
			return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError,
				"driver_contract_violation", "codex: WorkspaceWrite driver invoked with no Engagement.Workdir — refusing to run workspace-write with an unpinned cwd")
		}
		sandbox = "workspace-write"
		dir = *e.Workdir
	}

	if d.limitReads && dir == "" {
		if e.Workdir == nil || *e.Workdir == "" {
			return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", "codex: a read-limited ask has no folder of its own")
		}
		dir = *e.Workdir
	}
	name := d.Command("codex", d.cfg.Getenv)
	pinned, pinErr := driver.PinCodexSeatExecutable(name, d.cfg.Runner)
	if pinErr != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "seat_unavailable", pinErr.Error())
	}
	defer func() {
		if err := pinned.Close(); err != nil {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: codex pinned executable cleanup: %v\n", err)
		}
	}()
	closeHelper, err := d.openHelper(ctx, pinned.SHA256())
	if err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", err.Error())
	}
	defer closeHelper()
	sandboxFlags, limitArgs, err := d.sandboxArgs(sandbox, jobReads{dir: dir, base: e.BaseCommit, also: e.ReadAlso, closed: e.CloseAlso, program: pinned.Path(), project: e.Project})
	if err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", err.Error())
	}
	args := append([]string{"exec"}, sandboxFlags...)
	args = append(args,
		"--skip-git-repo-check",
		"--strict-config",
		ignoreUserConfigFlag,
		"--model", model,
		"--json",
		"-c", fmt.Sprintf("model_reasoning_effort=%q", effort),
		"-c", "features.memories=false",
	)
	args = append(args, seatContextArgs()...)
	args = append(args, d.commandArgs(limitArgs, e.Caller.Env())...)
	args = append(args, limitArgs...)
	// Withhold the hosted web tool from the request — the
	// net-mediated half no sandbox flag above can reach.
	args = append(args, d.toolArgs()...)
	runner, args := passPrompt(d.cfg.Runner, args, brief)

	var tap *provstream.Tap
	stopUsagePoll := func() {}
	if d.cfg.TelemetryEmitter != nil || e.FirstOutput != nil {
		mapper := newTelemetryMapper(e.EngagementID, d.cfg.BlobRoot)
		mapper.setTurn(e.Turn)
		tap = provstream.New(ctx, mapper, d.cfg.TelemetryEmitter, e.EngagementID, "codex",
			provstream.StallConfig{Timeout: provstream.ResolveStallTimeout(d.cfg.Getenv)})
		tap.SetFirstOutputCallback(e.FirstOutput)
		stopUsagePoll = startRolloutUsagePoll(ctx, d.cfg.TelemetryEmitter, d.cfg.CodexHome, e.EngagementID, e.Turn, "",
			ResolveRolloutUsagePollInterval(d.cfg.Getenv), mapper.observedThreadID)
	}

	managerSource := d.cfg.Environ()
	spawnEnv := d.spawnEnv(managerSource)
	if v := verifyEnvAllowlistForPlatform(spawnEnv, d.targetPlatform()); !v.OK {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError,
			"driver_contract_violation",
			fmt.Sprintf("codex: refusing to spawn with a secrets-allowlist violation: %s", v.Reason))
	}
	var tmpPlan workspaceTmpPlan
	if sandbox == "workspace-write" {
		tmpPlan, spawnEnv = d.workspaceTmpEnv(dir, spawnEnv)
	}
	if v := verifyEnvAllowlistForPlatform(spawnEnv, d.targetPlatform()); !v.OK {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError,
			"driver_contract_violation",
			fmt.Sprintf("codex: refusing to spawn with a secrets-allowlist violation: %s", v.Reason))
	}
	if sandbox == "workspace-write" {
		cleanup, err := createWorkspaceTmp(tmpPlan)
		if err != nil {
			return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", err.Error())
		}
		defer cleanup()
	}
	guard, gerr := newTrustGuard(d.cfg.CodexHome, dir)
	if gerr != nil {
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %v; a trust grant codex writes this run will not be reverted\n", gerr)
	}

	spawnEnv = pinned.SpawnEnv(spawnEnv, managerSource)
	if v := verifyEnvAllowlistForPlatform(spawnEnv, d.targetPlatform()); !v.OK {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError,
			"driver_contract_violation",
			fmt.Sprintf("codex: refusing to spawn with a secrets-allowlist violation: %s", v.Reason))
	}
	guardedEnv, err := d.spawnEnvFinalizer(d.Seat(), spawnEnv)
	if err != nil {
		failure, _ := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError,
			"driver_contract_violation", err.Error())
		return failure, err
	}
	run, err := d.prepareLaunch(ctx, launchPlan{model: model, program: pinned.Path(), source: pinned.Source(), sha: pinned.InstallSHA256(), args: args, env: driver.WithCaller(guardedEnv, e), job: jobReads{dir: dir, base: e.BaseCommit, also: e.ReadAlso, closed: e.CloseAlso, project: e.Project}, write: d.cfg.WorkspaceWrite})
	if err != nil {
		failure, failErr := d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "driver_contract_violation", err.Error())
		return driver.MarkCheckFailed(failure, err), failErr
	}
	defer d.FinishKeeping()
	defer run.stop()
	if err := d.verifyFencePinnedIdentity(pinned); err != nil {
		return d.buildFailureEnvelope(e, model, startedAt, time.Now().UTC(), envelope.StatusError, "seat_unavailable", err.Error())
	}
	d.recordPinnedSeatIdentity(pinned, run.env)
	var stderrBuf bytes.Buffer
	runCtx, started := d.helper.Watch(ctx, d.cfg.ProviderPidCallback)
	stdout, runErr := runner.Run(runCtx, run.path, run.args, dir, run.env, &stderrBuf, tap, started)
	runErr = sitepipe.Reason(runCtx, runErr)
	if guard != nil {
		if reverted, err := guard.restore(); err != nil {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: %v; check %s for a [projects] trust_level codex set for %v\n", err, guard.path, reverted)
		}
	}
	endedAt := time.Now().UTC()
	stopUsagePoll()
	if tap != nil {
		tap.Close()
		d.lastCoverage = tap.Coverage()
	}

	env, err := d.finishInvocation(e, model, startedAt, endedAt, stdout, runErr, &stderrBuf, nil)
	env = driver.DowngradeBinaryIdentityFence(e, env, string(d.Seat()), pinned.Verify())
	d.recordMissedSites(env, stdout)
	tellOutput(e, stdout)
	d.archiveFailureLog(env, stderrBuf.Bytes())
	return env, err
}

func (d *Driver) archiveFailureLog(env *envelope.Envelope, stderr []byte) {
	driver.ArchiveFailureLog(d.cfg.BlobRoot, env, stderr)
}

func (d *Driver) finishInvocation(e *driver.Engagement, model string, startedAt, endedAt time.Time, stdout []byte, runErr error, stderrBuf *bytes.Buffer, continuationFallback *envelope.Continuation) (*envelope.Envelope, error) {
	res := parseJSONLEvents(stdout)
	failure := func(code, msg string) (*envelope.Envelope, error) {
		env, err := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, code, msg)
		if continuationFallback != nil {
			env.Continuation = *continuationFallback
		}
		return env, err
	}

	if runErr != nil {
		if signin.IsLoginURLError(runErr) {
			return d.loginURLFailure(e, model, startedAt, endedAt, res, signin.Message, continuationFallback)
		}
		if errors.Is(runErr, errLimitsReplaced) {
			return failure("driver_contract_violation", fmt.Sprintf("codex: peer stopped this job because %v. %s", runErr, d.policyFix()))
		}
		if d.split() && !res.sawTurnStart && policyRefused(stderrBuf.String()) {
			d.policyStopped = true
			return failure("driver_contract_violation", d.statedLimitError().Error())
		}
		return failure("provider_invocation_failed", failureDetail(runErr, res, stderrBuf)+res.modelAdvice(continuationFallback != nil))
	}

	if len(res.responseParts) == 0 {
		code := "capture_failed"
		msg := "codex exec produced no agent_message text"
		if !res.sawTurnStart {
			code = "seat_unavailable"
			msg = "codex exec produced no turn.started event at all"
		}
		if res.failure != "" {
			msg = fmt.Sprintf("%s; provider: %s", msg, truncate(res.failure, 2000)) + res.modelAdvice(continuationFallback != nil)
		}
		return failure(code, msg)
	}

	if res.failure != "" {
		return failure(refusal.CodeProviderOutcomeAmbiguous,
			fmt.Sprintf("codex reported a turn-level failure alongside response text (ambiguous outcome, never inferred as success or refused): %s", truncate(res.failure, 2000)))
	}

	responseText := strings.Join(res.responseParts, "\n")
	threadID := res.threadID
	if threadID == "" && continuationFallback != nil && continuationFallback.ID != nil {
		threadID = *continuationFallback.ID
	}
	observed := ResolveObservedModel(d.cfg.CodexHome, threadID)
	var modelInfo envelope.Model
	switch {
	case observed == "":
		modelInfo = envelope.UnverifiedModel(model)
	case observed == model:
		o := observed
		s := "rollout_turn_context"
		modelInfo = envelope.Model{Requested: model, Observed: &o, Verification: envelope.Observed, Source: &s}
	default:
		o := observed
		s := "rollout_turn_context"
		modelInfo = envelope.Model{Requested: model, Observed: &o, Verification: envelope.Mismatch, Source: &s}
	}

	ref, err := blob.Write(d.cfg.BlobRoot, []byte(responseText))
	if err != nil {
		return failure("capture_failed", fmt.Sprintf("failed to archive response blob: %v", err))
	}

	continuation := envelope.NoneContinuation()
	if res.threadID != "" {
		tid := res.threadID
		continuation = envelope.Continuation{Kind: "thread", ID: &tid, Scope: envelope.ScopeAnySession}
	} else if continuationFallback != nil {
		continuation = *continuationFallback
	}

	usage := envelope.UnreportedUsage()
	if res.usage != nil {
		usage = *res.usage
	}

	return &envelope.Envelope{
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
	}, nil
}

func (d *Driver) loginURLFailure(e *driver.Engagement, model string, startedAt, endedAt time.Time, res turnResult, message string, continuationFallback *envelope.Continuation) (*envelope.Envelope, error) {
	env, err := d.buildFailureEnvelope(e, model, startedAt, endedAt, envelope.StatusError, signin.Code, message)
	if continuationFallback != nil {
		env.Continuation = *continuationFallback
	}
	if res.threadID != "" {
		threadID := res.threadID
		env.Continuation = envelope.Continuation{Kind: "thread", ID: &threadID, Scope: envelope.ScopeAnySession}
	}
	if len(res.responseParts) == 0 {
		return env, err
	}
	ref, writeErr := blob.Write(d.cfg.BlobRoot, []byte(strings.Join(res.responseParts, "\n")))
	if writeErr == nil {
		env.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
	}
	return env, err
}

func (d *Driver) buildFailureEnvelope(e *driver.Engagement, model string, startedAt, endedAt time.Time, status envelope.Status, code, msg string) (*envelope.Envelope, error) {
	env := &envelope.Envelope{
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
	return env, nil
}

func (d *Driver) buildEnvelope(e *driver.Engagement, res turnResult, err error) (*envelope.Envelope, error) {
	if err != nil {
		return d.buildFailureEnvelope(e, e.ModelRequested, time.Now().UTC(), time.Now().UTC(), envelope.StatusError, "capture_failed", err.Error())
	}
	if len(res.responseParts) == 0 {
		return d.buildFailureEnvelope(e, e.ModelRequested, time.Now().UTC(), time.Now().UTC(), envelope.StatusError, "capture_failed", "no agent_message in captured stream")
	}
	responseText := strings.Join(res.responseParts, "\n")
	ref, werr := blob.Write(d.cfg.BlobRoot, []byte(responseText))
	if werr != nil {
		return d.buildFailureEnvelope(e, e.ModelRequested, time.Now().UTC(), time.Now().UTC(), envelope.StatusError, "capture_failed", werr.Error())
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(d.Seat()),
		DriverTier:      string(d.Tier()),
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(e.ModelRequested),
		Usage:           envelope.UnreportedUsage(),
		Response: &envelope.Response{
			SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes,
		},
		StartedAt: now,
		EndedAt:   now,
	}, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func userHomeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return os.Getenv("HOME")
}

func homeFromEnv(env []string) string {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if ok && name == "HOME" && value != "" {
			return value
		}
	}
	return userHomeDir()
}

// Invoke runs `codex exec --json` for the given brief and normalizes the
// result into a §3 envelope. It never uses
// --dangerously-bypass-approvals-and-sandbox (unlike peer-consult.sh): the
// fence this slice grants for `ask` depends on --sandbox read-only being a
// real, structural mechanism.
func (d *Driver) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	d.announceUntested()
	env, err := d.underPolicy(e, func() (*envelope.Envelope, error) { return d.invoke(ctx, e, brief) })
	return d.recordUntested(env), err
}

// Resume runs `codex exec resume <thread-id>` for one recorded follow-up.
// Codex silently substitutes its CLI default model on resume unless --model
// is supplied again, so the requested model is repeated even though the
// thread already has a model-bearing first turn.
func (d *Driver) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	d.announceUntested()
	env, err := d.underPolicy(e, func() (*envelope.Envelope, error) { return d.resume(ctx, e, msg) })
	return d.recordUntested(env), err
}

func (d *Driver) announceUntested() {
	d.checkNote = ""
	if d.untested != "" {
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", d.untested)
	}
}

func (d *Driver) recordUntested(env *envelope.Envelope) *envelope.Envelope {
	if env != nil && d.checkNote != "" {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeNoComparison, Message: d.checkNote})
	}
	if env != nil && d.untested != "" {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeSeatVersionUntested, Message: d.untested})
	}
	if env != nil && d.toolServers != "" {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeToolServers, Message: d.toolServers})
	}
	return env
}
