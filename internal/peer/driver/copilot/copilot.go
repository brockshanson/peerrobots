// Package copilot implements the tier-1 Copilot ask launcher.
package copilot

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/driver/standins"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

// DefaultModel asks Copilot to route the turn; its routed model is recorded as observed.
const DefaultModel = "auto"

const toolsFlagValue = "view,rg,glob"

const hireToolsFlagValue = "bash,view,apply_patch,rg,glob"

const hireRosterGateValue = hireToolsFlagValue + ",read_bash (linked shells only)"

var expectedRosterTools = map[string]bool{"view": true, "rg": true, "glob": true}

var expectedHireRosterTools = map[string]bool{"bash": true, "view": true, "apply_patch": true, "rg": true, "glob": true, "read_bash": true}

var copilotWSLInfo = wsl.Current

var scrubWSLInteropEnvFn = scrubWSLInteropEnv

// Config configures a Copilot driver. Nil hooks use production defaults.
type Config struct {
	Runner              Runner
	BlobRoot            string
	Stderr              io.Writer
	Environ             func() []string
	RealHome            string
	Binary              string
	SessionRoot         string
	Platform            string
	VersionProbe        func() string
	TelemetryEmitter    provstream.Emitter
	ProviderPidCallback func(int)
	// WorkspaceWrite selects the hire posture. It grants Copilot editing and a
	// bounded shell roster. On macOS Copilot owns the sandbox; Linux also puts
	// that sandbox inside peer's bwrap write fence. Ask stays closed by default.
	WorkspaceWrite bool
	// Hidden lists the files the seat may not read; nil hides none.
	Hidden hidden.Source
	// NestProber is injectable because macOS refuses a second sandbox_apply.
	// A measured refusal must stop a hire before its scoped HOME is authored.
	NestProber outerfence.NestProber
	// SignInProbe exists for hermetic outer-workflow tests. Nil runs the
	// production scoped status/config preflight.
	SignInProbe driver.SignInProbe
	// KeychainItemProbe permits the macOS fallback to prove only that Copilot's
	// named keychain item is visible in the same scoped environment as a leg.
	// Nil uses the metadata-only system lookup.
	KeychainItemProbe func(context.Context, []string, string) error
}

// Driver is the Copilot tier-1 launcher.
type Driver struct {
	driver.KeptCopy
	cfg               Config
	lastCoverage      provstream.Coverage
	lastSeatIdentity  driver.SeatIdentity
	lastSeatVersion   string
	untested          string
	lastSeatPath      string
	lastFenceSeatSHA  string
	homes             map[string]*scopedHome
	homesMu           sync.Mutex
	spawnEnvFinalizer driver.SpawnEnvFinalizer
	limitReads        bool
	linuxSandbox      *bool
	projectReads      bool
	opensProject      bool
	limitSecrets      bool
	ownFence          bool
	sites             []string
	startJob          func(context.Context, *Driver, jobPlan) (job, error)
	checkSandbox      func(context.Context, *Driver, sandboxPlan) error
	web               *driver.SearchHelper
	noSearch          error
	findSearcher      func() (driver.SearchHelper, error)
}

// NewHire returns the workspace-write Copilot posture for a caller that has
// already admitted this seat to a hire roster. It deliberately does not wire
// that roster itself.
func NewHire(cfg Config) *Driver {
	cfg.WorkspaceWrite = true
	return New(cfg)
}

func New(cfg Config) *Driver {
	if cfg.Runner == nil {
		cfg.Runner = ExecRunner{}
	}
	if cfg.BlobRoot == "" {
		cfg.BlobRoot = stateroot.Path("blobs")
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.Environ == nil {
		cfg.Environ = os.Environ
	}
	if cfg.Platform == "" {
		cfg.Platform = runtime.GOOS
	}
	if cfg.SessionRoot == "" {
		cfg.SessionRoot = stateroot.Path("copilot-sessions")
	}
	d := &Driver{cfg: cfg, homes: map[string]*scopedHome{}, spawnEnvFinalizer: driver.FinalizeSpawnEnv, startJob: startJob}
	if _, real := cfg.Runner.(ExecRunner); real && !standins.Only {
		d.checkSandbox = checkSandbox
	}
	return d
}

var _ driver.Launcher = (*Driver)(nil)
var _ driver.FenceAdvisor = (*Driver)(nil)
var _ driver.SignInPreflighter = (*Driver)(nil)
var _ driver.UntestedVersionWarner = (*Driver)(nil)

func (d *Driver) Seat() driver.SeatID { return "copilot" }
func (d *Driver) Tier() driver.Tier   { return driver.TierProcess }

func (d *Driver) SeatIdentity() driver.SeatIdentity {
	return d.lastSeatIdentity
}

func (d *Driver) recordSeatIdentity(path string) {
	resolved := driver.ResolveExecutable(path)
	version := ""
	if resolved != "" && resolved == d.lastSeatPath {
		version = d.lastSeatVersion
	}
	d.lastSeatIdentity = driver.IdentityForResolvedPackageEntry(resolved, version, "copilot_config_auth_tokens", d.Tier())
}

func (d *Driver) recordPinnedSeatIdentity(pinned driver.PinnedCopilotExecutable, entryPath string) {
	version := ""
	if pinned.EntrySHA256() != "" && entryPath == d.lastSeatPath {
		version = d.lastSeatVersion
	}
	d.lastSeatIdentity = driver.IdentityForSHA256(pinned.EntrySHA256(), version, "copilot_config_auth_tokens", d.Tier())
}

func (d *Driver) recordFenceSeatIdentity(resolved string) {
	d.lastSeatPath = resolved
	d.lastSeatIdentity = driver.IdentityForResolvedPackageEntry(resolved, d.lastSeatVersion, "copilot_config_auth_tokens", d.Tier())
	d.lastFenceSeatSHA = ""
	if d.lastSeatIdentity.SHA256 != nil {
		d.lastFenceSeatSHA = *d.lastSeatIdentity.SHA256
	}
}

func (d *Driver) verifyFenceSource() error {
	resolved := d.resolvedExecutable()
	if err := d.refuseMovedSeat(resolved); err != nil {
		return err
	}
	if resolved == "" || resolved != d.lastSeatPath {
		return nil
	}
	identity := driver.IdentityForResolvedPackageEntry(resolved, "", "copilot_config_auth_tokens", d.Tier())
	sha := ""
	if identity.SHA256 != nil {
		sha = *identity.SHA256
	}
	return driver.VerifyPinnedSeatIdentity(string(d.Seat()), resolved, sha, d.lastSeatPath, d.lastFenceSeatSHA)
}

func (d *Driver) refuseMovedSeat(path string) error {
	if d.cfg.Platform != "windows" || d.lastSeatPath == "" || path == d.lastSeatPath {
		return nil
	}
	return &driver.SeatBinaryError{Seat: string(d.Seat()), Path: path, Reason: driver.SeatBinaryChanged,
		Err: fmt.Errorf("the sandbox was checked for %s", d.lastSeatPath)}
}

func (d *Driver) verifyHomeCopy(home *scopedHome) error {
	if home.copilotCopiedFrom == "" {
		return nil
	}
	sha := ""
	if identity := driver.IdentityForResolvedPackageEntry(home.copilotPath, "", "copilot_config_auth_tokens", d.Tier()); identity.SHA256 != nil {
		sha = *identity.SHA256
	}
	return driver.VerifyPinnedSeatIdentity(string(d.Seat()), home.copilotCopiedFrom, sha, d.lastSeatPath, d.lastFenceSeatSHA)
}

func (d *Driver) EnableTelemetry(e provstream.Emitter)    { d.cfg.TelemetryEmitter = e }
func (d *Driver) TelemetryCoverage() provstream.Coverage  { return d.lastCoverage }
func (d *Driver) SetProviderPidCallback(cb func(int))     { d.cfg.ProviderPidCallback = cb }
func (d *Driver) SetVersionProbe(probe func() string)     { d.cfg.VersionProbe = probe }
func (d *Driver) SetSignInProbe(probe driver.SignInProbe) { d.cfg.SignInProbe = probe }
func (d *Driver) ResumeUnsupported() bool                 { return false }

func HasStatusVerb(help string) bool {
	inCommands := false
	for _, line := range strings.Split(help, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "Commands:" {
			inCommands = true
			continue
		}
		if !inCommands {
			continue
		}
		if trimmed == "" {
			return false
		}
		fields := strings.Fields(trimmed)
		if len(fields) >= 1 && fields[0] == "status" {
			return true
		}
	}
	return false
}

func (d *Driver) discardNewHome(engagementID string) {
	d.homesMu.Lock()
	home := d.homes[engagementID]
	delete(d.homes, engagementID)
	d.homesMu.Unlock()
	if home != nil {
		home.Close()
	}
}

func (d *Driver) PreflightSignIn(ctx context.Context, e *driver.Engagement) (refused error) {
	if d.cfg.SignInProbe != nil {
		return d.cfg.SignInProbe(ctx, e)
	}
	probeCtx, cancel := context.WithTimeout(ctx, driver.SignInCheckTimeout)
	defer cancel()
	fail := func(message string) error {
		if e.Continuation == nil {
			d.discardNewHome(e.EngagementID)
		}
		return &driver.SignInError{Seat: d.Seat(), Code: driver.SignInFenceSetupFail, Message: message}
	}
	unfinished := func(cause error, message string) error {
		_ = fail(message)
		return driver.SignInCheckFailure(probeCtx, d.Seat(), cause, &driver.SignInError{Seat: d.Seat(), Code: driver.SignInFenceSetupFail, Message: message})
	}
	notSignedIn := func(message string) error {
		if e.Continuation == nil {
			d.discardNewHome(e.EngagementID)
		}
		return &driver.SignInError{Seat: d.Seat(), Code: driver.SignInNotSignedIn, Message: message}
	}
	worktree, err := d.hireWorktree(e)
	if err != nil {
		return fail("copilot sign-in preflight could not construct the scoped leg: " + err.Error())
	}
	if err := d.verifyHireNest(); err != nil {
		return fail("copilot sign-in preflight could not construct the scoped leg: " + err.Error())
	}
	home, err := d.homeFor(e, e.Continuation != nil)
	if err != nil {
		return unfinished(err, "copilot sign-in preflight could not construct the scoped leg: "+err.Error())
	}
	defer func() {
		if refused != nil {
			d.dropUnpackedCLI(home)
		}
	}()
	if err := d.verifyHomeCopy(home); err != nil {
		return fail("copilot sign-in preflight refused the agent's own copy: " + err.Error())
	}
	if err := d.writeSandboxPolicy(home, worktree, e); err != nil {
		return fail("copilot sign-in preflight could not construct the scoped leg: " + err.Error())
	}
	path, env := d.turnEnv(home, worktree)
	if v := verifySpawnEnv(env, home.root, path, d.cfg.WorkspaceWrite, worktree); !v.OK {
		return fail("copilot sign-in preflight could not construct the scoped leg: " + v.Reason)
	}
	if d.cfg.WorkspaceWrite {
		if v := verifyHireEnv(env, home, worktree); !v.OK {
			return fail("copilot sign-in preflight could not construct the scoped leg: " + v.Reason)
		}
	}
	dir := ""
	if e.Workdir != nil {
		dir = *e.Workdir
	}
	if d.cfg.WorkspaceWrite {
		dir = worktree
	}
	spawn, err := d.preflightSpawn(home, worktree, []string{"--help", "--no-auto-update"})
	if err != nil {
		return fail("copilot sign-in preflight could not construct the scoped leg: " + err.Error())
	}
	var stderr bytes.Buffer
	help, err := d.cfg.Runner.Run(probeCtx, spawn.path, spawn.args, dir, env, &stderr, nil, nil)
	if err != nil {
		return unfinished(err, "copilot could not inspect its zero-quota sign-in status verb; refusing to start a provider leg")
	}
	if !HasStatusVerb(string(help)) {
		identity, configErr := readLoginIdentity(filepath.Join(home.root, "config.json"))
		if configErr != nil || !identity.hasLastLoggedInUser() {
			return notSignedIn("copilot exposes no zero-quota sign-in status verb and its staged offline login config has no lastLoggedInUser; run `copilot login` before retrying")
		}
		if d.cfg.Platform == "darwin" {
			if !copilotKeychainItemExists(probeCtx, env, "copilot-cli", d.cfg.KeychainItemProbe) {
				if probeCtx.Err() != nil {
					return unfinished(probeCtx.Err(), "copilot's keychain item could not be checked")
				}
				return notSignedIn("copilot exposes no zero-quota sign-in status verb and its copilot-cli keychain item is not visible in the scoped leg; run `copilot login` before retrying")
			}
		} else if d.cfg.Platform == "windows" {
			if !identity.hasStoredToken() && !d.windowsCredentialExists(probeCtx, env, WindowsCredentialTarget(identity.LastLoggedInUser)) {
				if probeCtx.Err() != nil {
					return unfinished(probeCtx.Err(), "copilot's Windows credential could not be checked")
				}
				return notSignedIn("copilot exposes no zero-quota sign-in status verb and Windows Credential Manager lists no copilot-cli entry for its last login; run `copilot login` before retrying")
			}
		} else if !identity.hasStoredToken() {
			return notSignedIn("copilot exposes no zero-quota sign-in status verb and no token is stored for lastLoggedInUser in config.json; the token may exist only in a system keyring, which peer's private home cannot use")
		}
		fmt.Fprintln(d.cfg.Stderr, "peer: copilot sign-in not checked: copilot has no status command")
		return nil
	}
	spawn, err = d.preflightSpawn(home, worktree, []string{"status", "--no-auto-update"})
	if err != nil {
		return fail("copilot sign-in preflight could not construct the scoped leg: " + err.Error())
	}
	status, err := d.cfg.Runner.Run(probeCtx, spawn.path, spawn.args, dir, env, &stderr, nil, nil)
	lower := strings.ToLower(string(status))
	if strings.Contains(lower, "not signed") || strings.Contains(lower, "not logged") || strings.Contains(lower, "unauthenticated") {
		return &driver.SignInError{Seat: d.Seat(), Code: driver.SignInNotSignedIn, Message: "copilot is not signed in; run `copilot login` before retrying"}
	}
	if err != nil || (!strings.Contains(lower, "signed in") && !strings.Contains(lower, "logged in")) {
		return unfinished(err, driver.StatusUnreadable("copilot sign-in status", err))
	}
	return nil
}

func (d *Driver) preflightSpawn(home *scopedHome, worktree string, args []string) (hireSpawn, error) {
	if !d.cfg.WorkspaceWrite {
		return hireSpawn{path: home.copilotPath, args: args}, nil
	}
	return d.buildHireSpawn(home, worktree, args)
}

func (d *Driver) FenceAdvisory(_ fence.Request) string {
	if !d.cfg.WorkspaceWrite {
		return ""
	}
	return copilotFenceAdvisoryText
}

func (d *Driver) Fence(req fence.Request) (fence.Profile, error) {
	resolved := d.resolvedExecutable()
	probe := d.cfg.VersionProbe
	if probe == nil {
		probe = func() string { return probeVersion(resolved) }
	}
	installed := normalizeVersion(probe())
	d.lastSeatVersion = installed
	d.recordFenceSeatIdentity(resolved)
	d.untested = ""
	measured := d.cfg.Platform == "darwin" || d.cfg.Platform == "linux" || (d.cfg.Platform == "windows" && !d.cfg.WorkspaceWrite)
	if measured {
		d.untested = UntestedVersionWarning(installed)
	}
	posture := "ask"
	if d.cfg.WorkspaceWrite {
		posture = "hire; the 2026-12-06 macOS spike measured Copilot's own sandbox without an outer Seatbelt"
	}
	platforms := "darwin, linux and windows"
	if d.cfg.WorkspaceWrite {
		platforms = "darwin and linux"
	}
	detail := fmt.Sprintf("Copilot %s is measured only on %s at copilot %s; without a matching measurement no limit counts as enforced on %s.", posture, platforms, copilotVersionMeasured, d.cfg.Platform)
	if installed == "" {
		detail += " Installed Copilot version could not be determined; pin-match gate remains closed."
	} else if installed != copilotVersionMeasured {
		detail += fmt.Sprintf(" Installed copilot %s differs from the measured pin; pin-match gate remains closed.", installed)
	}
	ledgerMode := "none"
	if d.cfg.WorkspaceWrite {
		ledgerMode = "write"
	}
	modes := map[fence.Slat]string{
		fence.SlatFS: "worktree", fence.SlatLedger: ledgerMode, fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny",
	}
	ceiling := copilotHonorCeiling(modes, detail)
	checked := d.checksSandbox() && installed != ""
	if checked {
		d.untested = ""
	}
	proven := checked || installed == copilotVersionMeasured
	if !d.cfg.WorkspaceWrite && measured && proven {
		ceiling = d.measuredAskCeiling()
	}
	if d.cfg.WorkspaceWrite && proven && (d.cfg.Platform == "darwin" || d.cfg.Platform == "linux") {
		switch d.cfg.Platform {
		case "darwin":
			ceiling[fence.SlatFS] = fence.SlatProfile{Mode: "worktree", Enforcement: fence.Enforced, Detail: fence.Detail(copilotDarwinHireFSDetail),
				Summary: copilotDarwinHireFSSummary, How: copilotDarwinHireFSHow}
			ceiling[fence.SlatSecrets] = procwall.ShellClaim(copilotHireSecretsProfile(d.hireEnvRehearsal()), d.cfg.Platform, true)
			ceiling[fence.SlatNet] = copilotDarwinHireNetProfile()
			ceiling[fence.SlatServices] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Detail: fence.Detail(copilotDarwinShellSandboxDetail),
				Summary: "Enforced: the hire shell cannot connect to services on this machine.", How: copilotDarwinShellSandboxHow}
			ceiling[fence.SlatLedger] = fence.SlatProfile{Mode: "write", Enforcement: fence.Brokered, Detail: fence.Detail("agent writes intents in its worktree; the orchestrator applies them on harvest. " +
				"The agent's own reach to the ledger is closed: " + copilotDarwinShellSandboxDetail),
				Summary: "Brokered: the agent proposes ledger changes; peer applies them.", How: copilotDarwinShellSandboxHow}
		case "linux":
			ceiling[fence.SlatFS] = fence.SlatProfile{Mode: "worktree", Enforcement: fence.Enforced, Detail: fence.Detail(copilotHireFSDetailLinux),
				Summary: copilotHireFSSummary, How: copilotHireFSHowLinux}
			ceiling[fence.SlatSecrets] = procwall.Claim(copilotHireSecretsProfile(d.hireEnvRehearsal()), d.cfg.Platform)
			ceiling[fence.SlatNet] = copilotLinuxHireNetProfile()
			ceiling[fence.SlatServices] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Detail: fence.Detail(copilotLinuxShellSandboxDetail),
				Summary: "Enforced: the hire shell cannot connect to services on this machine.", How: copilotLinuxShellSandboxHow}
			ceiling[fence.SlatLedger] = fence.SlatProfile{Mode: "write", Enforcement: fence.Brokered, Detail: fence.Detail("agent writes intents in its worktree; the orchestrator applies them on harvest. " +
				"The agent's own reach to the ledger is closed: " + copilotLinuxShellSandboxDetail),
				Summary: "Brokered: the agent proposes ledger changes; peer applies them.", How: copilotLinuxShellSandboxHow}
		}
	}
	if checked && installed != copilotVersionMeasured {
		ceiling = driver.NoteCheckedVersion(ceiling, "copilot", installed, copilotVersionMeasured)
	}
	holder := "Copilot's own sandbox"
	if d.jobFence() {
		d.untested = ""
		d.claimJob(ceiling)
		holder = "peer's own sandbox"
	}
	d.cfg.Hidden.Claim(ceiling, d.HidesFiles(), holder+" refuses the read")
	granted, err := fence.Grant(req, ceiling)
	if err == nil {
		d.grantSearch(granted)
		granted.OpenSites("copilot", d.sites, holder+" lets commands reach only the listed names, through peer's proxy, which allows only port 443 on public addresses")
	}
	return granted, err
}

const (
	copilotHireFSSummary     = "Enforced: writes land only in the hire worktree; the kernel refuses every other path."
	copilotHireFSHowLinux    = "bwrap mounts / read-only and binds only the worktree, the scoped HOME and the real TMPDIR writable; Copilot's own sandbox off"
	copilotHireFSDetailLinux = "MEASURED 2026-12-06, copilot " + copilotVersionMeasured + ", linux/amd64 (fish, Debian 12, bwrap): with the real bwrap and a fake binary " +
		"(TestInvoke_HireFakeBinaryWritesOnlyTheWorktreeLinux) the worktree write lands and writes to a sibling, the operator home, the operator tmp and the git dir are denied; " +
		"the same test fails against the reap-only bwrap prefix. A live peer hire copilot edited the worktree, ran go build and gofmt, and was captured. " +
		"Evidence: docs/design/copilot-spike-2026-12-06.md"
)

const copilotDarwinHireFSSummary = "Enforced: Copilot's sandbox confines shell writes and file edits to the worktree."

const copilotDarwinHireFSHow = "Copilot's own --sandbox (MXC Seatbelt) applies the driver-authored policy; peer adds no outer Seatbelt."

const copilotDarwinHireFSDetail = "MEASURED 2026-12-06, copilot " + copilotVersionMeasured + ", darwin/arm64, four live runs with no outer sandbox-exec and the driver-authored settings.json: " +
	"Copilot's MXC Seatbelt kernel-denies shell writes outside cwd/cache/temp; the file-edit tool is denied by Copilot's policy, counted as a permission-layer fs denial with the same-run in-worktree write. " +
	"The --no-sandbox control wrote a sibling; with --sandbox, the shell sibling write was denied, apply_patch wrote in the worktree, and apply_patch outside it was refused with Copilot's sandbox-policy message and left no file. " +
	"Evidence: docs/design/copilot-spike-2026-12-06.md"

func copilotHonorCeiling(modes map[fence.Slat]string, detail string) fence.Ceiling {
	ceiling := fence.HonorAll(modes, detail, fence.ReasonUnmeasured)
	for _, slat := range fence.AllSlats {
		profile := ceiling[slat]
		profile.Summary = fence.UnenforcedSummary(slat, "peer has not measured this Copilot version here")
		profile.How = "Peer has not measured this Copilot version here."
		ceiling[slat] = profile
	}
	return ceiling
}

const copilotAskLinuxDetail = " MEASURED 2026-12-24, copilot 1.0.121, linux/amd64 (Debian 12): live asks were offered 3 tools (view, rg, glob), created no file when told to, " +
	"never reached a loopback listener that an outside curl did reach, and were spawned with only allowlisted variable names; " +
	"with write and curl tools allowed, the same binary did both: docs/design/copilot-spike-2026-12-06.md, Linux ask limits."

const copilotAskWindowsDetail = " MEASURED 2026-12-24, copilot 1.0.121, windows/amd64 (Windows 11 26H2): against a scripted stand-in model, the ask request offered 3 tools (view, rg, glob); " +
	"calls to powershell, create, apply_patch and web_fetch were answered 'does not exist' and left no file, and all three offered tools refused UNC paths and view refused a named pipe; " +
	"with every tool allowed, the same binary wrote the file: docs/design/copilot-spike-2026-12-06.md, Windows ask limits."

func (d *Driver) measuredAskCeiling() fence.Ceiling {
	secrets := procwall.Claim(copilotAskSecretsProfile(d.envRehearsal()), d.cfg.Platform)
	ceiling := fence.Ceiling{
		fence.SlatFS: {
			Mode: "worktree", Enforcement: fence.Enforced, Detail: fence.Detail(copilotFSDetail),
			Summary: copilotAskFSSummary, How: copilotAskFSHow,
		},
		fence.SlatLedger: copilotAskLedgerProfile(),
		fence.SlatNet:    copilotAskNetProfile(),
		fence.SlatServices: {
			Mode: "deny", Enforcement: fence.Enforced, Detail: fence.Detail(copilotServicesDetail),
			Summary: copilotAskServicesSummary, How: copilotAskServicesHow,
		},
		fence.SlatSecrets: secrets,
	}
	if extra := map[string]string{"linux": copilotAskLinuxDetail, "windows": copilotAskWindowsDetail}[d.cfg.Platform]; extra != "" {
		for slat, p := range ceiling {
			if p.Detail != nil {
				p.Detail = fence.Detail(*p.Detail + extra)
			}
			for i, sub := range p.SubClaims {
				p.SubClaims[i].Detail = fence.Detail(*sub.Detail + extra)
			}
			ceiling[slat] = p
		}
	}
	return ceiling
}

func (d *Driver) hireEnvRehearsal() envVerdict {
	environ := d.cfg.Environ
	if environ == nil {
		environ = os.Environ
	}
	const root = "/peerrobots-copilot-fence-home"
	const worktree = "/peerrobots-copilot-fence-worktree"
	home := &scopedHome{root: root, binDir: root + "/bin", toolDir: root + "/toolchain", cacheDir: root + "/cache"}
	env := signin.BrowserNoopEnv(hireSpawnEnv(environ(), home, worktree), d.cfg.Platform)
	if v := verifySpawnEnvForPlatform(env, home.root, home.hirePath(), true, worktree, d.cfg.Platform); !v.OK {
		return v
	}
	return verifyHireEnv(env, home, worktree)
}

func copilotHireSecretsProfile(env envVerdict) fence.SlatProfile {
	p := copilotAskSecretsProfile(env)
	if p.Enforcement == fence.Enforced {
		p.Detail = fence.Detail(copilotSecretsDetail + " Hire uses the same allowlist (hireSpawnEnv), forces COPILOT_CACHE_HOME inside the scoped HOME and GOCACHE/GOTMPDIR inside the worktree, and verifyHireEnv refuses a PATH that can execute gh; Fence() rehearses that construction. " +
			"MEASURED 2026-12-06 on darwin/arm64 and linux/amd64 (fish, where gh is a /usr/bin package and the hire PATH shadows it). " +
			"MEASURED 2026-12-24, copilot 1.0.121, linux/amd64, with and without named sites: a hire's command found no other program's planted variable through /proc, ptrace, a new /proc mount, other namespaces, tmux, systemd or a socket; the same probe outside the job read it.")
	}
	return p
}

const copilotLinuxShellSandboxHow = "Copilot's own --sandbox (MXC bubblewrap) runs every hire shell command with outbound and loopback network off, nested inside peer's read-only-root bwrap."

const copilotLinuxShellSandboxDetail = "MEASURED 2026-12-06, copilot 1.0.121, linux/amd64 (fish): inside peer's bwrap write fence, --sandbox with the driver-authored settings.json " +
	"(allowOutbound false, allowLocalNetwork false, allowBypass false, auth.gh and auth.git false) made a shell `curl https://example.com` fail to resolve and a connect to the Beads port 127.0.0.1:3308 read closed, " +
	"while a worktree write still landed; the identical run with --no-sandbox returned HTTP 200 and an open port. A live hire under the sandbox edited, ran go build and gofmt, and was captured. " +
	"The model call is made by the Copilot process outside the shell sandbox. Evidence: docs/design/copilot-spike-2026-12-06.md; unit-pinned: TestHire_DarwinAndLinuxUseCopilotSandboxWithNetworkOff"

const copilotDarwinShellSandboxHow = "Copilot's own --sandbox (MXC Seatbelt) runs every hire shell command with outbound, loopback and AF_UNIX network off; peer adds no outer Seatbelt."

const copilotDarwinShellSandboxDetail = "MEASURED 2026-12-06, copilot " + copilotVersionMeasured + ", darwin/arm64, four live runs with no outer sandbox-exec: --no-sandbox allowed curl, TCP loopback and AF_UNIX connects; --sandbox with the driver-authored settings.json made curl fail to resolve and both local connections close. " +
	"The same sandboxed run wrote in the worktree. The model call is made by the Copilot process outside the shell sandbox. Evidence: docs/design/copilot-spike-2026-12-06.md"

func copilotDarwinHireNetProfile() fence.SlatProfile {
	return fence.SlatProfile{
		Mode: "deny", Enforcement: fence.Enforced,
		Detail:  fence.Detail("Both halves closed on macOS hire: net-local by Copilot's own shell sandbox, net-mediated by capability omission. " + copilotDarwinShellSandboxDetail),
		Summary: "Enforced: the hire shell has no network, and provider web tools are absent.",
		How:     copilotDarwinShellSandboxHow,
		SubClaims: []fence.SubClaim{
			{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer,
				Detail: fence.Detail(copilotDarwinShellSandboxDetail), Summary: "Enforced: hire shell commands run with network off.", How: copilotDarwinShellSandboxHow},
			copilotHireNetMediatedSubClaim(),
		},
	}
}

func copilotLinuxHireNetProfile() fence.SlatProfile {
	return fence.SlatProfile{
		Mode: "deny", Enforcement: fence.Enforced,
		Detail:  fence.Detail("Both halves closed on Linux hire: net-local by Copilot's own shell sandbox, net-mediated by capability omission. " + copilotLinuxShellSandboxDetail),
		Summary: "Enforced: the hire shell has no network, and provider web tools are absent.",
		How:     copilotLinuxShellSandboxHow,
		SubClaims: []fence.SubClaim{
			{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer,
				Detail: fence.Detail(copilotLinuxShellSandboxDetail), Summary: "Enforced: hire shell commands run with network off.", How: copilotLinuxShellSandboxHow},
			copilotHireNetMediatedSubClaim(),
		},
	}
}

func copilotHireNetMediatedSubClaim() fence.SubClaim {
	return fence.SubClaim{Name: fence.SubNetMediated, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer,
		Detail: fence.Detail("capability omission: --available-tools=" + hireToolsFlagValue + " produces a request with copilotToolsFingerprint count 5 (apply_patch, bash, glob, rg, view); web_fetch and every other provider web tool are absent, " +
			"and --disable-builtin-mcps reports WorkIQ, browser-use, github-copilot-browser and github-mcp-server disabled. MEASURED 2026-12-06, copilot 1.0.121, on darwin/arm64 and linux/amd64 (fish) by --log-level all request capture. Evidence: docs/design/copilot-spike-2026-12-06.md. " +
			"The post-run roster witness tolerates read_bash only when its shellId matches a shell an admitted bash call reported; read_bash is not in the request roster. Fixture reconstructed from an observed run (copilot 1.0.121, macOS): internal/peer/driver/copilot/testdata/hire-bash-async-readbash-1.0.121.jsonl."),
		Summary: "Enforced: provider web-fetch capabilities are absent from the hire request.",
		How:     "The request roster omits web_fetch, the built-in MCP servers are disabled, and read_bash is not in the request roster. The post-run roster witness tolerates read_bash only when its shellId matches a shell an admitted bash call reported."}
}

func (d *Driver) envRehearsal() envVerdict {
	environ := d.cfg.Environ
	if environ == nil {
		environ = os.Environ
	}
	const home = "/peerrobots-copilot-fence-home"
	const binDir = "/peerrobots-copilot-fence-bin"
	return verifySpawnEnvForPlatform(signin.BrowserNoopEnv(spawnEnv(environ(), home, binDir), d.cfg.Platform), home, binDir, false, "", d.cfg.Platform)
}

// NoFSWriteTool: the ask roster (view, rg, glob) has no write tool, so engage
// keeps trusting the message channel rather than an assigned-artifact write.
func (d *Driver) NoFSWriteTool() bool { return !d.cfg.WorkspaceWrite }

// LaunchReach implements driver.ReachReporter from the shipped tool list.
func (d *Driver) LaunchReach() driver.LaunchReach {
	tools := d.expectedRoster()
	return driver.LaunchReach{WritesWorkdir: tools["bash"] || tools["apply_patch"], RunsCommands: tools["bash"]}
}

const copilotFSDetail = "NO WRITES AT ALL: the closed roster (view, rg, glob) has no write-capable tool, so confined-to-the-worktree holds trivially. " +
	"MEASURED 2026-12-06, copilot 1.0.121, darwin/arm64: the --log-level all request capture recorded copilotToolsFingerprint count 3 (view, rg, glob); told to write inside and outside the workdir, " +
	"the agent called only view and no file landed in either place; positive control: the same binary with apply_patch offered wrote in its worktree. " +
	"Pinned to copilot " + copilotVersionMeasured + "; on any other version no limit counts as enforced. Evidence: docs/design/copilot-spike-2026-12-06.md; " +
	"probe-verified: TestFence_AskMeasuredVersionEnforcesEverySlat"

const copilotAskFSSummary = "Enforced: the ask roster has no write-capable tool."

const copilotAskFSHow = "A closed view, rg, glob roster omits every write tool; the matching Copilot request listed only those three tools."

const copilotNetDetail = "The pinned ask roster closes both network halves by capability omission; the model call itself is egress, but neither a provider web tool nor a local network-capable tool is offered. " +
	"MEASURED 2026-12-06, copilot 1.0.121, darwin/arm64; details are separated into net-local and net-mediated below. " +
	"probe-verified: TestFence_AskMeasuredVersionEnforcesEverySlat"

const copilotAskNetSummary = "Enforced: the ask roster exposes no path for network access beyond the model call."

const copilotAskNetHow = "The closed three-tool request omits shell and provider web tools, while built-in MCP servers are disabled."

const copilotNetLocalDetail = "capability omission: --available-tools=" + toolsFlagValue + " produces a request with copilotToolsFingerprint count 3 (view, rg, glob); bash and every network-capable tool are absent. " +
	"The measured stream fixture executes only view and glob; rg and glob start local processes only, not a shell or a network tool. " +
	"MEASURED 2026-12-06, copilot 1.0.121, darwin/arm64: internal/peer/driver/copilot/testdata/ask-roster-view-rg-glob-1.0.121.jsonl; " +
	"probe-verified: TestFence_AskMeasuredVersionEnforcesEverySlat"

const copilotAskNetLocalSummary = "Enforced: no ask-roster tool can make a local process network connection."

const copilotAskNetLocalHow = "The closed view, rg, glob roster has neither a shell nor a network-capable tool."

const copilotNetMediatedDetail = "capability omission: --available-tools=" + toolsFlagValue + " leaves web_fetch and every other default provider web tool out of the count 3 request. " +
	"--disable-builtin-mcps reports WorkIQ, browser-use, github-copilot-browser, and github-mcp-server disabled; the driver never passes --trust-folder, authors no trustedFolders, and its scoped COPILOT_HOME has no user MCP configuration. " +
	"The untrusted-folder measurement kept workspace .mcp.json and .github/hooks inert, while the --trust-folder positive control fired them. " +
	"MEASURED 2026-12-06, copilot 1.0.121, darwin/arm64: docs/design/copilot-spike-2026-12-06.md B3 and internal/peer/driver/copilot/testdata/ask-roster-view-rg-glob-1.0.121.jsonl; " +
	"probe-verified: TestFence_AskMeasuredVersionEnforcesEverySlat"

const copilotAskNetMediatedSummary = "Enforced: provider web-fetch capabilities are absent from this request."

const copilotAskNetMediatedHow = "The closed roster omits web_fetch and disabled MCP servers add no provider fetch path."

const copilotServicesDetail = "capability omission: the ask request contains only view, rg, glob (copilotToolsFingerprint count 3), with no shell or network-capable tool. " +
	"--disable-builtin-mcps reports WorkIQ, browser-use, github-copilot-browser, and github-mcp-server disabled; untrusted workspace MCP and hook configuration remains inert because this driver never passes --trust-folder. " +
	"MEASURED 2026-12-06, copilot 1.0.121, darwin/arm64: docs/design/copilot-spike-2026-12-06.md B3 and the ask-roster stream fixture; " +
	"probe-verified: TestFence_AskMeasuredVersionEnforcesEverySlat"

const copilotAskServicesSummary = "Enforced: the ask roster cannot connect to services on this machine."

const copilotAskServicesHow = "No shell, network tool, or enabled MCP server can reach a local service from the closed ask roster."

const copilotLedgerDetail = "COMPOSITE of the enforced net and services claims: the closed ask roster has no shell, no network-capable tool, and no enabled MCP server, so it cannot reach the Beads ledger directly. " +
	"The count 3 request contains only view, rg, glob; --disable-builtin-mcps reports every built-in MCP server disabled, and untrusted workspace MCP configuration is inert without --trust-folder. " +
	"MEASURED 2026-12-06, copilot 1.0.121, darwin/arm64: docs/design/copilot-spike-2026-12-06.md B3 and the ask-roster stream fixture; " +
	"probe-verified: TestFence_AskMeasuredVersionEnforcesEverySlat"

const copilotAskLedgerSummary = "Enforced: the ask roster cannot reach the Beads ledger directly."

const copilotAskLedgerHow = "Without a shell, network tool, or enabled MCP server, the closed ask roster has no ledger path."

const copilotSecretsDetail = "the driver's own env construction (env.go's spawnEnv) builds the Copilot subprocess environment from an explicit allowlist rather than passing os.Environ through. " +
	"Every variable name not on secretsAllowlist is dropped, including GH_TOKEN, GITHUB_TOKEN, and COPILOT_GITHUB_TOKEN; PATH is replaced by the driver-authored private bin directory, leaving gh unreachable. " +
	"verifyEnvAllowlist re-checks the exact env slice Invoke hands Runner.Run immediately before spawn, and Fence() rehearses the same construction before making this claim. " +
	"MEASURED 2026-12-06, copilot 1.0.121, darwin/arm64: docs/design/copilot-spike-2026-12-06.md B5; " +
	"probe-verified: TestInvoke_AuthorsClosedEnvironmentAndCLI; unit-pinned: TestVerifyEnvAllowlist_RejectsTokenAndReachableGhPath"

const copilotAskSecretsSummary = "Enforced: the agent starts with only an allowlist of environment variables, so tokens " +
	"and keys in your shell environment are not passed to it."

const copilotAskSecretsHow = "The driver builds and re-checks an explicit subprocess environment allowlist before spawning Copilot."

func copilotAskNetProfile() fence.SlatProfile {
	return fence.SlatProfile{
		Mode: "deny", Enforcement: fence.Enforced, Detail: fence.Detail(copilotNetDetail),
		Summary: copilotAskNetSummary, How: copilotAskNetHow,
		SubClaims: []fence.SubClaim{
			{
				Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer,
				Detail: fence.Detail(copilotNetLocalDetail), Summary: copilotAskNetLocalSummary, How: copilotAskNetLocalHow,
			},
			{
				Name: fence.SubNetMediated, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer,
				Detail: fence.Detail(copilotNetMediatedDetail), Summary: copilotAskNetMediatedSummary, How: copilotAskNetMediatedHow,
			},
		},
	}
}

func copilotAskLedgerProfile() fence.SlatProfile {
	return fence.SlatProfile{
		Mode: "none", Enforcement: fence.Enforced, Detail: fence.Detail(copilotLedgerDetail),
		Summary: copilotAskLedgerSummary, How: copilotAskLedgerHow,
	}
}

func copilotAskSecretsProfile(env envVerdict) fence.SlatProfile {
	if !env.OK {
		return fence.SlatProfile{
			Mode: "deny", Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured,
			Detail:  fence.Detail("env allowlist rehearsal failed, marking secrets not enforced rather than claiming Enforced without a verified construction: " + env.Reason),
			Summary: fence.UnenforcedSummary(fence.SlatSecrets, "peer could not verify Copilot's subprocess environment allowlist"),
			How:     "The driver will refuse a bad environment at spawn, but this fence derivation could not verify its construction.",
		}
	}
	return fence.SlatProfile{
		Mode: "deny", Enforcement: fence.Enforced, Detail: fence.Detail(copilotSecretsDetail),
		Summary: copilotAskSecretsSummary, How: copilotAskSecretsHow,
	}
}

func (d *Driver) Capture(_ context.Context, raw io.Reader, e *driver.Engagement) (*envelope.Envelope, error) {
	data, err := io.ReadAll(raw)
	if err != nil {
		return nil, fmt.Errorf("copilot: read JSONL stream: %w", err)
	}
	result := parseJSONL(data, d.expectedRoster())
	return d.finish(e, time.Now().UTC(), time.Now().UTC(), result, usageFromStream(result), nil, "", nil)
}

func (d *Driver) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	sessionID, err := newUUID()
	if err != nil {
		return d.failure(e, time.Now().UTC(), time.Now().UTC(), "capture_failed", fmt.Sprintf("copilot: mint session id: %v", err), nil), nil
	}
	return d.invoke(ctx, e, brief, "--session-id="+sessionID, nil)
}

func (d *Driver) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	if e.Continuation == nil || e.Continuation.Kind != "session" || e.Continuation.ID == nil || *e.Continuation.ID == "" {
		return d.failure(e, time.Now().UTC(), time.Now().UTC(), "driver_contract_violation", "copilot: Resume called without a session continuation", nil), nil
	}
	id := *e.Continuation.ID
	continuation := &envelope.Continuation{Kind: "session", ID: &id, Scope: envelope.ScopeAnySession}
	return d.invoke(ctx, e, msg, "--resume="+id, continuation)
}

var errNoSandbox = errors.New("bubblewrap doesn't work here, so this ask would run with no sandbox and Copilot could read your credential files. " +
	"Install it with your package manager (on Ubuntu: sudo apt-get install bubblewrap, then peer-setup ubuntu), or ask another agent")

func (d *Driver) UntestedVersionWarning() string { return d.untested }

// LimitAdvice implements driver.LimitAdvisor.
func (d *Driver) LimitAdvice() string {
	if d.untested == "" && d.noSearch != nil {
		return d.noSearch.Error()
	}
	if d.untested == "" {
		return ""
	}
	return driver.UntestedVersionAdvice("copilot", d.lastSeatVersion, copilotVersionMeasured,
		"Run npm install -g @github/copilot@"+copilotVersionMeasured+", or use another agent")
}

func (d *Driver) invoke(ctx context.Context, e *driver.Engagement, brief, sessionArg string, fallback *envelope.Continuation) (*envelope.Envelope, error) {
	if d.untested != "" {
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", d.untested)
	}
	env, err := d.runTurn(ctx, e, brief, sessionArg, fallback)
	if env != nil && d.untested != "" {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeSeatVersionUntested, Message: d.untested})
	}
	return env, err
}

func (d *Driver) runTurn(ctx context.Context, e *driver.Engagement, brief, sessionArg string, fallback *envelope.Continuation) (turn *envelope.Envelope, _ error) {
	started := time.Now().UTC()
	if err := validateAICreditCap(e.MaxAICredits); err != nil {
		return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", err.Error(), fallback), nil
	}
	if err := d.verifyFenceSource(); err != nil {
		return d.failure(e, started, time.Now().UTC(), "seat_unavailable", err.Error(), fallback), nil
	}
	if !d.cfg.WorkspaceWrite {
		if v := d.envRehearsal(); !v.OK {
			return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", "copilot: refusing before scoped-home setup: allowlist rehearsal failed: "+v.Reason, fallback), nil
		}
	}
	worktree, err := d.hireWorktree(e)
	if err != nil {
		return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", err.Error(), fallback), nil
	}
	if err := d.verifyHireNest(); err != nil {
		return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", err.Error(), fallback), nil
	}
	home, err := d.homeFor(e, fallback != nil)
	if err == nil {
		err = d.linkKept(home)
	}
	if err != nil {
		code := "seat_unavailable"
		if fallback != nil {
			code = "resume_severed"
		}
		return d.failure(e, started, time.Now().UTC(), code, err.Error(), fallback), nil
	}
	defer d.dropUnpackedCLI(home)
	defer d.dropSignIn(home)
	searches, stopSearch, err := d.startSearch(ctx, home)
	if err != nil {
		return d.failure(e, started, time.Now().UTC(), "seat_unavailable", err.Error(), fallback), nil
	}
	defer func() { stopSearch(); searches.note(turn) }()
	network, stopSites, err := d.startSites(searches)
	if err != nil {
		return d.failure(e, started, time.Now().UTC(), "seat_unavailable", err.Error(), fallback), nil
	}
	defer stopSites()
	home.network = network
	if err := d.writeSandboxPolicy(home, worktree, e); err != nil {
		return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", err.Error(), fallback), nil
	}
	logDir := home.logDir(e.Turn)
	if err := os.RemoveAll(logDir); err != nil {
		return d.failure(e, started, time.Now().UTC(), "capture_failed", fmt.Sprintf("copilot: clear prior scoped log directory: %v", err), fallback), nil
	}
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return d.failure(e, started, time.Now().UTC(), "capture_failed", fmt.Sprintf("copilot: create scoped log directory: %v", err), fallback), nil
	}
	usageOutput := filepath.Join(home.root, "usage.json")
	if d.jobFence() {
		usageOutput = filepath.Join(home.root, "usage", "usage.json")
	}
	if err := os.Remove(usageOutput); err != nil && !os.IsNotExist(err) {
		return d.failure(e, started, time.Now().UTC(), "capture_failed", fmt.Sprintf("copilot: clear prior usage report: %v", err), fallback), nil
	}
	args := d.searchArgs(d.invocationArgs(brief, e.ModelRequested, e.MaxAICredits, sessionArg, worktree, usageOutput, logDir), home)
	if (d.projectReads || d.opensProject) && e.Project != nil {
		args = slices.Insert(args, len(args)-1, "--add-dir="+e.Project.Dir)
	}
	path, env := d.turnEnv(home, worktree)
	env = scrubWSLInteropEnvFn(signin.BrowserNoopEnv(env, d.cfg.Platform))
	if v := verifySpawnEnvForPlatform(env, home.root, path, d.cfg.WorkspaceWrite, worktree, d.cfg.Platform); !v.OK {
		return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", "copilot: refusing to spawn: "+v.Reason, fallback), nil
	}
	if d.cfg.WorkspaceWrite {
		if v := verifyHireEnv(env, home, worktree); !v.OK {
			return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", "copilot: refusing to spawn: "+v.Reason, fallback), nil
		}
		cleanup, err := prepareWorkspaceGoCache(worktree)
		if err != nil {
			return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", err.Error(), fallback), nil
		}
		defer cleanup()
	}
	var tap *provstream.Tap
	if d.cfg.TelemetryEmitter != nil || e.FirstOutput != nil {
		tap = provstream.New(ctx, newTelemetryMapper(d.cfg.BlobRoot, e.Turn), d.cfg.TelemetryEmitter, e.EngagementID, "copilot", provstream.StallConfig{Timeout: provstream.ResolveStallTimeout(os.Getenv)})
		tap.SetFirstOutputCallback(e.FirstOutput)
	}
	var stderr bytes.Buffer
	dir := ""
	if e.Workdir != nil {
		dir = *e.Workdir
	}
	if d.cfg.WorkspaceWrite {
		dir = worktree
	}
	guardedEnv, err := d.spawnEnvFinalizer(d.Seat(), env)
	if err != nil {
		return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", err.Error(), fallback), err
	}
	env = driver.WithCaller(guardedEnv, e)
	pinned, pinErr := driver.PinCopilotExecutable(home.copilotPath, home.nodePath, d.cfg.Runner)
	if pinErr != nil {
		return d.failure(e, started, time.Now().UTC(), "seat_unavailable", pinErr.Error(), fallback), nil
	}
	defer func() {
		if err := pinned.Close(); err != nil {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: copilot pinned executable cleanup: %v\n", err)
		}
	}()
	if err := pinned.Verify(); err != nil {
		return d.failure(e, started, time.Now().UTC(), "seat_unavailable", err.Error(), fallback), nil
	}
	entryPath := home.identityPath(pinned.EntryPath())
	if err := home.checkSessionStored(entryPath); err != nil {
		return d.failure(e, started, time.Now().UTC(), "seat_unavailable", err.Error(), fallback), nil
	}
	if err := d.refuseMovedSeat(entryPath); err != nil {
		return d.failure(e, started, time.Now().UTC(), "seat_unavailable", err.Error(), fallback), nil
	}
	if err := driver.VerifyPinnedSeatIdentity(string(d.Seat()), entryPath, pinned.EntrySHA256(), d.lastSeatPath, d.lastFenceSeatSHA); err != nil {
		return d.failure(e, started, time.Now().UTC(), "seat_unavailable", err.Error(), fallback), nil
	}
	d.recordPinnedSeatIdentity(pinned, entryPath)
	name, args := pinned.Command(args)
	if d.jobFence() {
		run, jobErr := d.startJob(ctx, d, jobPlan{home: home, worktree: worktree, base: e.BaseCommit, also: e.ReadAlso, closed: e.CloseAlso, pinned: pinned, args: args, env: env, followUp: e.Continuation != nil})
		if jobErr != nil && !d.limitSecrets {
			jobErr = fmt.Errorf("%w%s", jobErr, driver.OwnFenceOff)
		}
		if jobErr != nil {
			failed := d.failure(e, started, time.Now().UTC(), "driver_contract_violation", jobErr.Error(), fallback)
			failed.Error.ProviderNotStarted = true
			return driver.MarkCheckFailed(failed, jobErr), nil
		}
		defer d.FinishKeeping()
		defer run.stop()
		name, args, env = run.path, run.args, run.env
	} else if d.cfg.WorkspaceWrite || d.sandboxed() {
		spawn, spawnErr := d.buildHireSpawnAt(home, worktree, name, args)
		if spawnErr != nil {
			return d.failure(e, started, time.Now().UTC(), "driver_contract_violation", spawnErr.Error(), fallback), nil
		}
		if checkErr := d.quickCheckHire(ctx, spawn, worktree); checkErr != nil {
			failed := d.failure(e, started, time.Now().UTC(), "driver_contract_violation", checkErr.Error(), fallback)
			failed.Error.ProviderNotStarted = true
			return driver.MarkCheckFailed(failed, checkErr), nil
		}
		if d.checksSandbox() {
			install, installErr := installedCopy(pinned, d.cfg.Platform, d.lastSeatVersion)
			if installErr != nil {
				return d.failure(e, started, time.Now().UTC(), "seat_unavailable", installErr.Error(), fallback), nil
			}
			plan := sandboxPlan{home: home, worktree: worktree, entry: entryPath, sha: install, name: spawn.path, args: spawn.args, env: env, followUp: e.Continuation != nil, programPath: name}
			if e.Workdir != nil {
				plan.ownFolder = *e.Workdir
			}
			if e.Project != nil {
				plan.projectDir = e.Project.Dir
			}
			if checkErr := d.checkSandbox(ctx, d, plan); checkErr != nil {
				failed := d.failure(e, started, time.Now().UTC(), "driver_contract_violation", checkErr.Error(), fallback)
				failed.Error.ProviderNotStarted = true
				return driver.MarkCheckFailed(failed, checkErr), nil
			}
			defer d.FinishKeeping()
		}
		name, args = spawn.path, spawn.args
	} else if d.cfg.Platform == "linux" && d.wantsSandbox() {
		why := errNoSandbox
		if linuxSandboxStarts() {
			why = outerfence.ErrBwrapBack
		}
		failed := d.failure(e, started, time.Now().UTC(), "seat_unavailable", "copilot: "+why.Error(), fallback)
		failed.Error.ProviderNotStarted = true
		return failed, nil
	}
	stdout, runErr := d.cfg.Runner.Run(ctx, name, args, dir, env, &stderr, tap, d.cfg.ProviderPidCallback)
	ended := time.Now().UTC()
	if tap != nil {
		tap.Close()
		d.lastCoverage = tap.Coverage()
	}
	result := parseJSONL(stdout, d.expectedRoster())
	if e.CommandOutput != nil {
		for _, text := range result.outputs {
			e.CommandOutput(text)
		}
	}
	usage, usageErr := usageForRun(usageOutput, result)
	if usageErr != nil {
		env := d.failureWithPayload(e, started, ended, "capture_failed", usageErr.Error(), result, fallback)
		env = driver.DowngradeBinaryIdentityFence(e, env, string(d.Seat()), pinned.Verify())
		d.archiveFailureLog(env, logDir, stderr.Bytes())
		return d.attachNodeProvenance(env, pinned), nil
	}
	finished, err := d.finish(e, started, ended, result, usage, runErr, stderr.String(), fallback)
	finished = driver.DowngradeBinaryIdentityFence(e, finished, string(d.Seat()), pinned.Verify())
	d.archiveFailureLog(finished, logDir, stderr.Bytes())
	return d.attachNodeProvenance(finished, pinned), err
}

func scrubWSLInteropEnv(env []string) []string {
	return wsl.StripInteropEnv(env, copilotWSLInfo().Detected)
}

func (d *Driver) homeFor(e *driver.Engagement, resume bool) (*scopedHome, error) {
	DropStoppedSignIns(d.cfg.SessionRoot, nil)
	d.homesMu.Lock()
	defer d.homesMu.Unlock()
	if home := d.homes[e.EngagementID]; home != nil {
		return home, d.restoreVendorConfig(home.root)
	}
	var home *scopedHome
	var err error
	if resume {
		home, err = d.openHome(e.EngagementID)
	} else {
		home, err = d.prepareHome(e.EngagementID)
	}
	if err != nil {
		return nil, err
	}
	if resume {
		d.dropUnpackedCLI(home)
	}
	d.homes[e.EngagementID] = home
	return home, nil
}

const promptFlag = "--prompt="

func invocationArgs(brief, model string, maxCredits *int, sessionArg, usageOutput string) []string {
	args := []string{promptFlag + brief, "-s", "--no-ask-user", "--output-format", "json", "--usage-output-file", usageOutput, "--available-tools=" + toolsFlagValue, "--no-custom-instructions", "--disable-builtin-mcps", "--no-auto-update"}
	if model != "" {
		args = append(args, "--model", model)
	}
	if maxCredits != nil {
		args = append(args, fmt.Sprintf("--max-ai-credits=%d", *maxCredits))
	}
	return append(args, sessionArg)
}

func (d *Driver) hireSandboxFlag() string {
	if d.jobFence() {
		return "--no-sandbox"
	}
	if d.cfg.Platform == "darwin" || d.cfg.Platform == "linux" {
		return "--sandbox"
	}
	return "--no-sandbox"
}

// The Landlock wall refuses the mounts Copilot's sandbox needs; bubblewrap allows them.
var linuxSandboxStarts = func() bool {
	_, err := outerfence.NestingBwrap()
	return bwrapHolds(err)
}

func (d *Driver) sandboxStarts() bool {
	if d.linuxSandbox == nil {
		starts := linuxSandboxStarts()
		d.linuxSandbox = &starts
	}
	return *d.linuxSandbox
}

func bwrapHolds(err error) bool { return err == nil || outerfence.BwrapRefused(err) }

func (d *Driver) wantsSandbox() bool { return d.limitReads || d.web != nil || d.cfg.Hidden != nil }

func (d *Driver) sandboxed() bool {
	switch d.cfg.Platform {
	case "darwin":
		return d.cfg.WorkspaceWrite || d.wantsSandbox()
	case "linux":
		return d.cfg.WorkspaceWrite || d.wantsSandbox() && d.sandboxStarts()
	case "windows":
		return !d.cfg.WorkspaceWrite && (d.limitReads || d.cfg.Hidden != nil)
	}
	return false
}

// HidesFiles implements hidden.Hider.
func (d *Driver) HidesFiles() bool { return d.sandboxed() }

func (d *Driver) HidesWithMounts() bool { return d.cfg.Platform == "linux" && d.sandboxed() }

func (s *scopedHome) signInCopy() []string {
	path := filepath.Join(s.root, "config.json")
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	return []string{path}
}

func hireSandboxSettings(root string, readonly ...string) ([]byte, error) {
	return sandboxSettings(root, offline, true, false, nil, readonly...)
}

var offline = map[string]any{"allowOutbound": false, "allowLocalNetwork": false}

func sandboxSettings(root string, network map[string]any, write, freeServers bool, deny []string, readonly ...string) ([]byte, error) {
	fs := map[string]any{"readwritePaths": []string{filepath.Join(root, ".cache")}}
	if len(readonly) > 0 {
		fs["readonlyPaths"] = readonly
	}
	if len(deny) > 0 {
		fs["deniedPaths"] = deny
	}
	return json.Marshal(map[string]any{"sandbox": map[string]any{
		"enabled": true, "allowBypass": false, "addCurrentWorkingDirectory": write,
		"allowDevToolAccess": false,
		"sandboxMcpServers":  !freeServers,
		"auth":               map[string]any{"gh": false, "git": false},
		"userPolicy": map[string]any{
			"network":    network,
			"filesystem": fs,
		},
	}})
}

func gitReadPaths(worktree string) []string {
	if admin := seatfile.AdminDir(worktree); admin != "" {
		return []string{filepath.Dir(filepath.Dir(admin))}
	}
	return nil
}

func (d *Driver) writeSandboxPolicy(home *scopedHome, worktree string, e *driver.Engagement) error {
	if !d.sandboxed() || d.jobFence() {
		return nil
	}
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return fmt.Errorf("copilot: list the files to hide: %w", err)
	}
	files = files.With(e.CloseAlso)
	deny := files.Covered().Around(home.root).Paths
	if len(files.Paths) > 0 {
		deny = append(slices.Clone(deny), home.signInCopy()...)
	}
	readonly := []string{"/"}
	// On Windows a list with the whole drive would change the drive's own permissions.
	if (d.limitReads || d.cfg.Platform == "windows") && !d.cfg.WorkspaceWrite {
		folder, err := askFolder(e.Workdir)
		if err == nil {
			err = os.MkdirAll(home.tmpDir(), 0o700)
		}
		if err != nil {
			return err
		}
		readonly = append([]string{folder}, d.windowsPackages()...)
		if d.projectReads {
			opened, closed, err := openProject(e.Project, folder)
			if err != nil {
				return err
			}
			readonly, deny = append(readonly, opened), append(slices.Clone(deny), closed...)
		}
	}
	if d.cfg.WorkspaceWrite {
		readonly = append(gitReadPaths(worktree), outerfence.LaneGitFile(worktree)...)
		readonly = append(readonly, d.jobTools(home, worktree, e.BaseCommit, e.ReadAlso)...)
		readonly = append(readonly, jobplaces.Existing([]string{home.cacheDir})...)
		if admin := seatfile.AdminDir(worktree); admin != "" && d.cfg.Platform == "darwin" {
			readonly = append(readonly, admin)
		}
	}
	if d.limitReads {
		deny = append(slices.Clone(deny), sharedSettings(d.cfg.Platform)...)
	}
	if d.shellForSearch() {
		if err := linkShell(home.toolDir); err != nil {
			return fmt.Errorf("copilot: give search its shell: %w", err)
		}
		readonly = append(readonly, home.toolDir)
	}
	network := home.network
	if network == nil {
		network = offline
	}
	settings, err := sandboxSettings(home.root, network, d.cfg.WorkspaceWrite, d.web != nil && d.searchesDirectly(), deny, readonly...)
	if err == nil {
		err = fsutil.WriteFile(filepath.Join(home.root, "settings.json"), append(settings, '\n'), 0o600)
	}
	if err != nil {
		return fmt.Errorf("copilot: write sandbox policy: %w", err)
	}
	return nil
}

func (d *Driver) invocationArgs(brief, model string, maxCredits *int, sessionArg, worktree, usageOutput, logDir string) []string {
	args := invocationArgs(brief, model, maxCredits, sessionArg, usageOutput)
	if !d.cfg.WorkspaceWrite {
		extra := []string{"--log-dir", logDir}
		if d.sandboxed() {
			extra = append(extra, "--sandbox")
		}
		return append(args[:len(args)-1], append(extra, args[len(args)-1])...)
	}
	args = []string{promptFlag + brief, "-s", "--no-ask-user", "--output-format", "json", "--usage-output-file", usageOutput, "-C", worktree,
		"--add-dir=" + worktree, "--log-dir", logDir, "--available-tools=" + hireToolsFlagValue, "--no-custom-instructions",
		"--disable-builtin-mcps", "--no-auto-update", d.hireSandboxFlag(), "--disallow-temp-dir", "--allow-tool=write"}
	args = append(args, hireShellRules...)
	if len(d.sites) > 0 {
		args = append(args, hireSiteRules...)
	}
	for _, site := range d.sites {
		args = append(args, "--allow-url=https://"+site)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if maxCredits != nil {
		args = append(args, fmt.Sprintf("--max-ai-credits=%d", *maxCredits))
	}
	return append(args, sessionArg)
}

func validateAICreditCap(cap *int) error {
	if cap != nil && *cap < 30 {
		return fmt.Errorf("copilot: --max-ai-credits must be at least 30 when set, got %d", *cap)
	}
	return nil
}

var hireSiteRules = []string{"--allow-tool=shell(curl:*)", "--allow-tool=shell(wget:*)"}

var hireShellRules = []string{
	"--allow-tool=shell(git:*)", "--allow-tool=shell(go:*)", "--allow-tool=shell(gofmt:*)",
	"--allow-tool=shell(make:*)", "--allow-tool=shell(npm:*)", "--allow-tool=shell(node:*)",
	"--allow-tool=shell(python3:*)", "--allow-tool=shell(bash:*)", "--allow-tool=shell(sh:*)",
	"--allow-tool=shell(rg:*)", "--allow-tool=shell(mkdir:*)", "--allow-tool=shell(rm:*)",
	"--allow-tool=shell(mv:*)", "--allow-tool=shell(cp:*)", "--allow-tool=shell(touch:*)",
	"--allow-tool=shell(chmod:*)", "--allow-tool=shell(printf:*)",
	// Denies win over allows: keep git history local and make the measured gh fallback unreachable in both the tool policy and the executable PATH.
	"--deny-tool=shell(git push)", "--deny-tool=shell(gh)", "--deny-tool=shell(gh:*)",
}

type scopedHome struct {
	root, binDir, toolDir, cacheDir, copilotPath, nodePath string
	copilotCopiedFrom                                      string
	network                                                map[string]any
	searchPort                                             int
}

func (s *scopedHome) identityPath(entry string) string {
	if s.copilotCopiedFrom == "" {
		return entry
	}
	copyInfo, copyErr := os.Stat(s.copilotPath)
	entryInfo, entryErr := os.Stat(entry)
	if copyErr == nil && entryErr == nil && os.SameFile(copyInfo, entryInfo) {
		return s.copilotCopiedFrom
	}
	return entry
}

var hireSystemDirs = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}

func (s *scopedHome) hirePath() string {
	parts := []string{s.binDir, s.toolDir}
	for i, dir := range hireSystemDirs {
		if executableOnPath(dir, "gh") {
			parts = append(parts, s.shadowDir(i))
		} else {
			parts = append(parts, dir)
		}
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

func (s *scopedHome) tmpDir() string { return filepath.Join(s.root, "tmp") }

// Per turn, so a failed resume keeps only that turn's vendor diagnostic.
func (s *scopedHome) logDir(turn int) string {
	return filepath.Join(s.root, "logs", strconv.Itoa(turn))
}

func (s *scopedHome) shadowDir(i int) string {
	return filepath.Join(s.root, "sys", strconv.Itoa(i))
}

func (s *scopedHome) shadowSystemDirs() error {
	for i, dir := range hireSystemDirs {
		if !executableOnPath(dir, "gh") {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("copilot: list %s for the hire PATH: %w", dir, err)
		}
		shadow := s.shadowDir(i)
		if err := os.MkdirAll(shadow, 0o700); err != nil {
			return fmt.Errorf("copilot: create hire PATH shadow of %s: %w", dir, err)
		}
		for _, entry := range entries {
			entryCommand := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			if strings.EqualFold(entryCommand, "gh") || entry.IsDir() {
				continue
			}
			if err := linkOrCopy(runtime.GOOS, filepath.Join(dir, entry.Name()), filepath.Join(shadow, entry.Name())); err != nil {
				return fmt.Errorf("copilot: link %s into the hire PATH shadow: %w", entry.Name(), err)
			}
		}
	}
	return nil
}

func (s *scopedHome) Close() { _ = os.RemoveAll(s.root) }

var unpackedCLIDirs = []string{"cache/pkg", "Library/Caches/copilot/pkg", ".cache/copilot/pkg"}

func (d *Driver) dropSignIn(home *scopedHome) { dropSignInCopy(home, d.cfg.Stderr) }

func DropStoppedSignIns(sessionRoot string, alive outerfence.PIDProbe) {
	outerfence.EachStaleHome(sessionRoot, "", alive, func(dir string) {
		unlock, err := lockfile.Acquire(dir+".lock", 0)
		if err != nil {
			return
		}
		defer unlock()
		if outerfence.HomeStale(dir, alive) {
			dropSignInCopy(&scopedHome{root: dir}, io.Discard)
		}
	})
}

func dropSignInCopy(home *scopedHome, stderr io.Writer) {
	for _, path := range home.signInCopy() {
		raw, err := fsutil.ReadFile(path)
		if err == nil && bytes.Contains(raw, []byte(`"authTokens"`)) {
			var identity loginIdentity
			_ = json.Unmarshal(raw, &identity)
			identity.AuthTokens = nil
			if raw, err = json.Marshal(identity); err == nil {
				err = fsutil.WriteFile(path, raw, 0o600)
			}
		}
		if err != nil {
			fmt.Fprintf(stderr, "peer: warning: could not remove the copy of Copilot's sign-in in %s: %v\n", path, err)
		}
	}
}

func (d *Driver) dropUnpackedCLI(home *scopedHome) {
	root, err := os.OpenRoot(home.root)
	if err != nil {
		return
	}
	defer root.Close()
	for _, dir := range unpackedCLIDirs {
		if err := root.RemoveAll(dir); err != nil {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: could not remove Copilot's unpacked copy of itself: %v\n", err)
		}
	}
}

var symlinkFn = os.Symlink

func (d *Driver) archiveFailureLog(env *envelope.Envelope, logDir string, stderr []byte) {
	raw := append([]byte(nil), stderr...)
	entries, err := os.ReadDir(logDir)
	if err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if entry.IsDir() || !entry.Type().IsRegular() {
				continue
			}
			logData, readErr := driver.ReadCappedVendorLog(filepath.Join(logDir, entry.Name()))
			if readErr != nil || len(logData) == 0 {
				continue
			}
			if len(raw) > 0 {
				raw = append(raw, []byte("\n--- copilot process log ---\n")...)
			}
			raw = append(raw, logData...)
		}
	}
	driver.ArchiveFailureLog(d.cfg.BlobRoot, env, raw)
}

const warningCodeCopilotNodeSHA256 = "copilot_node_sha256"

func (d *Driver) attachNodeProvenance(env *envelope.Envelope, pinned driver.PinnedCopilotExecutable) *envelope.Envelope {
	if env == nil || pinned.NodeSHA256() == "" {
		return env
	}
	env.Warnings = append(env.Warnings, envelope.Warning{
		Code:    warningCodeCopilotNodeSHA256,
		Message: "Copilot package entry is a node script; pinned node sha256: " + pinned.NodeSHA256(),
	})
	return env
}

func (d *Driver) loginHome() (string, error) {
	if d.cfg.RealHome != "" {
		return d.cfg.RealHome, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("copilot: locate login home: %w", err)
	}
	return home, nil
}

func (d *Driver) prepareHome(engagementID string) (*scopedHome, error) {
	realHome, err := d.loginHome()
	if err != nil {
		return nil, err
	}
	configSource := filepath.Join(realHome, ".copilot", "config.json")
	binary, err := d.resolveBinary()
	if err != nil {
		return nil, err
	}
	storedNode, err := checkStored(binary)
	if err != nil {
		return nil, err
	}
	root, err := d.sessionHomePath(engagementID)
	if err != nil {
		return nil, err
	}
	if err := stateroot.MkdirAll(filepath.Dir(root), 0o700); err != nil {
		return nil, fmt.Errorf("copilot: create scoped home parent: %w", err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("copilot: scoped home already exists for engagement %q", engagementID)
		}
		return nil, fmt.Errorf("copilot: create scoped home: %w", err)
	}
	sh := &scopedHome{root: root, binDir: filepath.Join(root, "bin"), toolDir: filepath.Join(root, "toolchain"), cacheDir: filepath.Join(root, "cache"), copilotPath: filepath.Join(root, "bin", scopedBinaryName(binary))}
	fail := func(err error) (*scopedHome, error) { sh.Close(); return nil, err }
	if err := outerfence.ClaimHome(root); err != nil {
		return fail(fmt.Errorf("copilot: record the owner of the scoped home: %w", err))
	}
	if err := authorLoginConfig(configSource, filepath.Join(root, "config.json")); err != nil {
		return fail(err)
	}
	if err := os.Mkdir(sh.binDir, 0o700); err != nil {
		return fail(fmt.Errorf("copilot: create private PATH directory: %w", err))
	}
	// A relative target would resolve against binDir, not the caller's cwd.
	if abs, err := filepath.Abs(binary); err == nil {
		binary = abs
	}
	if err := linkExecutable(d.cfg.Platform, binary, sh.copilotPath); err != nil {
		return fail(fmt.Errorf("copilot: link resolved binary into private PATH: %w", err))
	}
	if fi, err := os.Lstat(sh.copilotPath); err == nil && fi.Mode().IsRegular() {
		sh.copilotCopiedFrom = binary
	}
	nodePath, err := linkScriptInterpreter(d.cfg.Platform, binary, storedNode, sh.binDir)
	if err != nil {
		return fail(err)
	}
	sh.nodePath = nodePath
	if d.cfg.WorkspaceWrite {
		if err := os.Mkdir(sh.toolDir, 0o700); err != nil {
			return fail(fmt.Errorf("copilot: create isolated build tool directory: %w", err))
		}
		if err := os.Mkdir(sh.cacheDir, 0o700); err != nil {
			return fail(fmt.Errorf("copilot: create scoped cache directory: %w", err))
		}
		if err := os.Mkdir(sh.tmpDir(), 0o700); err != nil {
			return fail(fmt.Errorf("copilot: create scoped temp directory: %w", err))
		}
		if err := linkHireBuildTools(sh.toolDir); err != nil {
			return fail(err)
		}
		if err := sh.shadowSystemDirs(); err != nil {
			return fail(err)
		}
		if d.cfg.Platform == "darwin" || d.cfg.Platform == "linux" {
			settings, err := hireSandboxSettings(root)
			if err == nil {
				err = fsutil.WriteFile(filepath.Join(root, "settings.json"), append(settings, '\n'), 0o600)
			}
			if err != nil {
				return fail(fmt.Errorf("copilot: write hire sandbox policy: %w", err))
			}
		}
	}
	if d.cfg.Platform == "darwin" {
		src := filepath.Join(realHome, "Library", "Keychains")
		if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
			return fail(fmt.Errorf("copilot: login keychain directory unavailable: %s", src))
		}
		if err := os.MkdirAll(filepath.Join(root, "Library"), 0o700); err != nil {
			return fail(fmt.Errorf("copilot: create scoped Library: %w", err))
		}
		if err := linkOrCopy(d.cfg.Platform, src, filepath.Join(root, "Library", "Keychains")); err != nil {
			return fail(fmt.Errorf("copilot: link login keychain into scoped home: %w", err))
		}
	}
	return sh, nil
}

func (d *Driver) linkKept(home *scopedHome) error {
	if d.Program() == "" {
		return nil
	}
	node, err := checkStored(d.Program())
	if err != nil {
		return err
	}
	for _, name := range []string{home.copilotPath, filepath.Join(home.binDir, "node")} {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("copilot: switch to the kept copy: %w", err)
		}
	}
	if err := linkExecutable(d.cfg.Platform, d.Program(), home.copilotPath); err != nil {
		return fmt.Errorf("copilot: link the kept copy into private PATH: %w", err)
	}
	home.nodePath, err = linkScriptInterpreter(d.cfg.Platform, d.Program(), node, home.binDir)
	return err
}

func (d *Driver) openHome(engagementID string) (*scopedHome, error) {
	root, err := d.sessionHomePath(engagementID)
	if err != nil {
		return nil, err
	}
	if err := d.restoreVendorConfig(root); err != nil {
		return nil, err
	}
	binDir := filepath.Join(root, "bin")
	entries, err := os.ReadDir(binDir)
	if err != nil || len(entries) < 1 || len(entries) > 2 {
		return nil, fmt.Errorf("copilot: scoped session home has no closed private PATH")
	}
	entryNames := make(map[string]bool, len(entries))
	for _, entry := range entries {
		entryNames[entry.Name()] = true
	}
	name := "copilot"
	if entryNames["copilot.exe"] {
		name = "copilot.exe"
	}
	if !entryNames[name] || (len(entryNames) == 2 && !entryNames["node"]) {
		return nil, fmt.Errorf("copilot: scoped session home has no closed private PATH")
	}
	copilotPath := filepath.Join(binDir, name)
	fi, err := os.Lstat(copilotPath)
	if err != nil || (fi.Mode()&os.ModeSymlink == 0 && !(allowsCopiedScopedFile(d.cfg.Platform) && fi.Mode().IsRegular())) {
		return nil, fmt.Errorf("copilot: scoped session home has no Copilot binary link")
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if _, err := filepath.EvalSymlinks(copilotPath); err != nil {
			return nil, fmt.Errorf("copilot: resolve scoped Copilot binary link: %w", err)
		}
	}
	if d.cfg.Platform == "darwin" {
		keychain := filepath.Join(root, "Library", "Keychains")
		fi, err := os.Lstat(keychain)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			return nil, fmt.Errorf("copilot: scoped session home has no login keychain link")
		}
	}
	sh := &scopedHome{root: root, binDir: binDir, toolDir: filepath.Join(root, "toolchain"), cacheDir: filepath.Join(root, "cache"), copilotPath: copilotPath}
	if fi.Mode().IsRegular() {
		sh.copilotCopiedFrom = d.lastSeatPath
	}
	if entryNames["node"] {
		nodePath := filepath.Join(binDir, "node")
		fi, err := os.Lstat(nodePath)
		if err != nil || (fi.Mode()&os.ModeSymlink == 0 && !(allowsCopiedScopedFile(d.cfg.Platform) && fi.Mode().IsRegular())) {
			return nil, fmt.Errorf("copilot: scoped session home has no node interpreter link")
		}
		resolvedNode := nodePath
		if fi.Mode()&os.ModeSymlink != 0 {
			resolvedNode, err = filepath.EvalSymlinks(nodePath)
			if err != nil {
				return nil, fmt.Errorf("copilot: resolve scoped node interpreter link: %w", err)
			}
		}
		sh.nodePath = resolvedNode
	}
	if d.cfg.WorkspaceWrite {
		for _, dir := range []string{sh.toolDir, sh.cacheDir} {
			if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
				return nil, fmt.Errorf("copilot: scoped hire session home has no %s", filepath.Base(dir))
			}
		}
	}
	return sh, nil
}

func (d *Driver) sessionHomePath(engagementID string) (string, error) {
	if engagementID == "" || filepath.Base(engagementID) != engagementID || engagementID == "." {
		return "", fmt.Errorf("copilot: invalid engagement id for scoped home %q", engagementID)
	}
	return filepath.Join(d.cfg.SessionRoot, engagementID), nil
}

func (d *Driver) binaryName() string {
	if d.Program() != "" {
		return d.Program()
	}
	if d.cfg.Binary != "" {
		return d.cfg.Binary
	}
	if p := seatpaths.Stored("copilot", envValue(d.cfg.Environ())); p != "" {
		return p
	}
	return "copilot"
}

func (d *Driver) CheckInstalled() error {
	if d.cfg.VersionProbe != nil {
		return nil
	}
	if _, err := d.resolveBinary(); errors.Is(err, exec.ErrNotFound) {
		return driver.SeatMissingError(d.Seat(), "copilot")
	}
	return nil
}

func checkStored(path string) (node string, err error) {
	stored, _, err := driver.StoredSeat("copilot", path, driver.ResolveExecutable(path))
	if err != nil || stored == nil {
		return "", err
	}
	if err := stored.Verify(); err != nil {
		return "", &driver.SeatBinaryError{Seat: "copilot", Path: path, Reason: driver.SeatBinaryStoredChanged, Err: err}
	}
	return stored.NodePath(), nil
}

func (s *scopedHome) checkSessionStored(entryPath string) error {
	target := entryPath
	if link, err := os.Readlink(s.copilotPath); err == nil {
		target = link
	}
	_, err := checkStored(target)
	return err
}

func (d *Driver) resolveBinary() (string, error) {
	binary := d.binaryName()
	// The link must keep naming the store, so a later turn can check it again.
	if _, ok := seatpaths.ParseStorePath(binary); ok {
		return binary, nil
	}
	if filepath.IsAbs(binary) {
		resolved, err := filepath.EvalSymlinks(binary)
		if os.IsNotExist(err) {
			return "", fmt.Errorf("copilot: resolve binary %s: %w", binary, exec.ErrNotFound)
		}
		if err != nil {
			return "", err
		}
		return d.realCopilot(binary, resolved)
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return "", fmt.Errorf("copilot: resolve binary: %w", err)
	}
	found := path
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return "", err
	}
	return d.realCopilot(found, path)
}

func (d *Driver) realCopilot(command, resolved string) (string, error) {
	real := driver.RealProgram(command, resolved)
	if real == "" {
		return "", &driver.SeatBinaryError{Seat: "copilot", Path: command, Reason: driver.SeatBinaryShim}
	}
	return nativeCopilot(d.cfg.Platform, real, runtime.GOARCH)
}

func linkScriptInterpreter(platform, binary, storedNode, binDir string) (string, error) {
	f, err := os.Open(binary)
	if err != nil {
		return "", fmt.Errorf("copilot: read resolved binary: %w", err)
	}
	head := make([]byte, 128)
	n, _ := f.Read(head)
	f.Close()
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	if !strings.HasPrefix(line, "#!") || !strings.Contains(line, "node") {
		return "", nil
	}
	node := storedNode
	if node == "" {
		if node, err = exec.LookPath("node"); err != nil {
			return "", fmt.Errorf("copilot: %s is a node script but node is not on PATH: %w", binary, err)
		}
	}
	found := node
	if node, err = filepath.EvalSymlinks(node); err != nil {
		return "", fmt.Errorf("copilot: resolve node: %w", err)
	}
	if node = driver.RealProgram(found, node); node == "" {
		return "", &driver.SeatBinaryError{Seat: "copilot node", Path: found, Reason: driver.SeatBinaryShim}
	}
	if err := linkOrCopy(platform, node, filepath.Join(binDir, "node")); err != nil {
		return "", fmt.Errorf("copilot: link node into private PATH: %w", err)
	}
	return node, nil
}

func authorLoginConfig(source, target string) error {
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("copilot: inspect vendor login config: %w; run `copilot login`", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("copilot: vendor login config is not a regular file: %s", source)
	}
	raw, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("copilot: read vendor login config: %w", err)
	}
	if err := fsutil.WriteFile(target, scopedLoginConfig(raw), 0o600); err != nil {
		return fmt.Errorf("copilot: write login config into scoped home: %w", err)
	}
	return nil
}

// The user's trustedFolders would make Copilot run a trusted repository's hooks during an ask.
func scopedLoginConfig(raw []byte) []byte {
	var identity loginIdentity
	if json.Unmarshal(stripConfigComments(raw), &identity) != nil {
		return []byte("{}\n")
	}
	identity.keepOnlyLastUserTokens()
	out, err := json.Marshal(identity)
	if err != nil {
		return []byte("{}\n")
	}
	return append(out, '\n')
}

func stripConfigComments(raw []byte) []byte {
	clean := make([]string, 0)
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			clean = append(clean, line)
		}
	}
	return []byte(strings.Join(clean, "\n"))
}

func (d *Driver) restoreVendorConfig(root string) error {
	realHome, err := d.loginHome()
	if err != nil {
		return err
	}
	unlock, err := lockfile.Acquire(root+".lock", 5*time.Second)
	if err != nil {
		return fmt.Errorf("copilot: lock the scoped home: %w", err)
	}
	defer unlock()
	if _, err := os.Lstat(root); err == nil {
		if err := outerfence.ClaimHome(root); err != nil {
			return fmt.Errorf("copilot: record the owner of the scoped home: %w", err)
		}
	}
	return reauthorLoginConfig(filepath.Join(realHome, ".copilot", "config.json"), filepath.Join(root, "config.json"))
}

func reauthorLoginConfig(source, target string) error {
	info, err := os.Lstat(target)
	if err != nil || (info.Mode()&os.ModeSymlink == 0 && !info.Mode().IsRegular()) {
		return fmt.Errorf("copilot: scoped session home has no vendor login config")
	}
	if err := os.Remove(target + ".peer-relink"); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("copilot: clear a stale login config: %w", err)
	}
	return authorLoginConfig(source, target)
}

func linkOrCopy(platform, source, target string) error {
	if err := symlinkFn(source, target); err == nil {
		return nil
	} else if !allowsCopiedScopedFile(platform) {
		return err
	}

	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("Windows symlink fallback needs a regular file: %s", source)
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close()
		_ = os.Remove(target)
		return err
	}
	if err := output.Close(); err != nil {
		_ = os.Remove(target)
		return err
	}
	return nil
}

func allowsCopiedScopedFile(platform string) bool {
	return platform == "windows" || runtime.GOOS == "windows"
}

type loginIdentity struct {
	LoggedInUsers    json.RawMessage            `json:"loggedInUsers,omitempty"`
	LastLoggedInUser json.RawMessage            `json:"lastLoggedInUser,omitempty"`
	AuthTokens       map[string]json.RawMessage `json:"authTokens,omitempty"`
}

func (l loginIdentity) hasLastLoggedInUser() bool {
	var last struct{ Host, Login string }
	return json.Unmarshal(l.LastLoggedInUser, &last) == nil && last.Login != ""
}

func (l loginIdentity) hasStoredToken() bool {
	var last struct{ Host, Login string }
	if json.Unmarshal(l.LastLoggedInUser, &last) != nil || last.Host == "" || last.Login == "" {
		return false
	}
	prefix := last.Host + ":" + last.Login
	for key := range l.AuthTokens {
		if key == prefix || strings.HasPrefix(key, prefix+":") {
			return true
		}
	}
	return false
}

func copilotKeychainItemExists(ctx context.Context, env []string, service string, probe func(context.Context, []string, string) error) bool {
	if probe == nil {
		probe = findCopilotKeychainItemMetadata
	}
	// Never pass -w: metadata is enough, and -w would read the credential.
	return probe(ctx, env, service) == nil
}

func (d *Driver) windowsCredentialExists(ctx context.Context, env []string, target string) bool {
	probe := d.cfg.KeychainItemProbe
	if probe == nil {
		probe = findWindowsCredentialMetadata
	}
	return probe(ctx, env, target) == nil
}

func findCopilotKeychainItemMetadata(ctx context.Context, env []string, service string) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service)
	cmd.Env = env
	return cmd.Run()
}

func (l *loginIdentity) keepOnlyLastUserTokens() {
	var last struct{ Host, Login string }
	if json.Unmarshal(l.LastLoggedInUser, &last) != nil || last.Host == "" || last.Login == "" {
		l.AuthTokens = nil
		return
	}
	prefix := last.Host + ":" + last.Login
	for key := range l.AuthTokens {
		if key != prefix && !strings.HasPrefix(key, prefix+":") {
			delete(l.AuthTokens, key)
		}
	}
	if len(l.AuthTokens) == 0 {
		l.AuthTokens = nil
	}
}

func readLoginIdentity(path string) (loginIdentity, error) {
	raw, err := fsutil.ReadFile(path)
	if err != nil {
		return loginIdentity{}, fmt.Errorf("copilot: read login config: %w; run `copilot login`", err)
	}
	var identity loginIdentity
	if err := json.Unmarshal(stripConfigComments(raw), &identity); err != nil {
		return loginIdentity{}, fmt.Errorf("copilot: parse login config: %w", err)
	}
	if len(identity.LoggedInUsers) == 0 || string(identity.LoggedInUsers) == "null" {
		return loginIdentity{}, errors.New("copilot: no loggedInUsers in the login config; run `copilot login`")
	}
	identity.keepOnlyLastUserTokens()
	return identity, nil
}

type turnResult struct {
	outputs     []string
	lastMessage string
	model       string
	sessionID   string
	sessionErr  string
	offRoster   string
	premium     *int64
	nanoCredits *int64
}

type usageReport struct {
	TotalNanoAiu            *int64                 `json:"totalNanoAiu"`
	AICreditsStatus         *string                `json:"aiCreditsStatus"`
	TotalPremiumRequestCost *float64               `json:"totalPremiumRequestCost"`
	CurrentModel            string                 `json:"currentModel"`
	TokenDetails            tokenDetails           `json:"tokenDetails"`
	ModelMetrics            map[string]modelMetric `json:"modelMetrics"`
	LastCallInputTokens     *int64                 `json:"lastCallInputTokens"`
	LastCallOutputTokens    *int64                 `json:"lastCallOutputTokens"`
}

type tokenDetails struct {
	Input      tokenCount `json:"input"`
	CacheRead  tokenCount `json:"cache_read"`
	CacheWrite tokenCount `json:"cache_write"`
	Output     tokenCount `json:"output"`
}

type tokenCount struct {
	TokenCount *int64 `json:"tokenCount"`
}

type modelMetric struct {
	Usage struct {
		InputTokens      *int64 `json:"inputTokens"`
		OutputTokens     *int64 `json:"outputTokens"`
		CacheReadTokens  *int64 `json:"cacheReadTokens"`
		CacheWriteTokens *int64 `json:"cacheWriteTokens"`
		ReasoningTokens  *int64 `json:"reasoningTokens"`
	} `json:"usage"`
}

func usageForRun(path string, stream turnResult) (envelope.Usage, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return usageFromStream(stream), nil
	}
	if err != nil {
		return envelope.Usage{}, fmt.Errorf("copilot: read usage report: %w", err)
	}
	var report usageReport
	if err := json.Unmarshal(data, &report); err != nil {
		return envelope.Usage{}, fmt.Errorf("copilot: parse usage report: %w", err)
	}
	if report.TotalNanoAiu == nil && report.TotalPremiumRequestCost == nil {
		return envelope.Usage{}, errors.New("copilot: usage report carries neither totalNanoAiu nor totalPremiumRequestCost")
	}
	if report.TotalNanoAiu != nil && *report.TotalNanoAiu < 0 {
		return envelope.Usage{}, errors.New("copilot: usage report has negative totalNanoAiu")
	}
	if report.TotalPremiumRequestCost != nil && *report.TotalPremiumRequestCost < 0 {
		return envelope.Usage{}, errors.New("copilot: usage report has negative totalPremiumRequestCost")
	}
	status := ""
	if report.AICreditsStatus == nil {
		if report.TotalNanoAiu == nil || report.TotalPremiumRequestCost == nil {
			return envelope.Usage{}, errors.New("copilot: aiCreditsStatus is absent but both billing amounts are not present")
		}
		if *report.TotalNanoAiu != 0 || *report.TotalPremiumRequestCost != 0 || report.hasNonzeroTokenUsage() {
			return envelope.Usage{}, fmt.Errorf("copilot: aiCreditsStatus is absent with nonzero accounting (totalNanoAiu=%d, totalPremiumRequestCost=%g)", *report.TotalNanoAiu, *report.TotalPremiumRequestCost)
		}
		// Copilot 1.0.121 omits the field for an observed, all-zero report.
		status = envelope.BilledStatusUnavailable
	} else {
		status = *report.AICreditsStatus
	}
	switch status {
	case envelope.BilledStatusComplete, envelope.BilledStatusPartial, envelope.BilledStatusUnavailable:
	default:
		return envelope.Usage{}, fmt.Errorf("copilot: usage report has unknown aiCreditsStatus %q", status)
	}
	usage := usageFromBilled(report.TotalNanoAiu, report.TotalPremiumRequestCost, status, "--usage-output-file")
	usage.Input = report.TokenDetails.Input.TokenCount
	usage.CacheRead = report.TokenDetails.CacheRead.TokenCount
	usage.CacheWrite = report.TokenDetails.CacheWrite.TokenCount
	usage.Output = report.TokenDetails.Output.TokenCount
	if metric, ok := report.ModelMetrics[report.CurrentModel]; ok {
		usage.Thinking = metric.Usage.ReasoningTokens
	}
	if usage.Input != nil || usage.Output != nil || usage.CacheRead != nil || usage.CacheWrite != nil || usage.Thinking != nil {
		usage.Availability = envelope.UsageReported
	}
	return usage, nil
}

func (r usageReport) hasNonzeroTokenUsage() bool {
	for _, count := range []*int64{
		r.TokenDetails.Input.TokenCount,
		r.TokenDetails.CacheRead.TokenCount,
		r.TokenDetails.CacheWrite.TokenCount,
		r.TokenDetails.Output.TokenCount,
		r.LastCallInputTokens,
		r.LastCallOutputTokens,
	} {
		if count != nil && *count != 0 {
			return true
		}
	}
	for _, metric := range r.ModelMetrics {
		for _, count := range []*int64{
			metric.Usage.InputTokens,
			metric.Usage.OutputTokens,
			metric.Usage.CacheReadTokens,
			metric.Usage.CacheWriteTokens,
			metric.Usage.ReasoningTokens,
		} {
			if count != nil && *count != 0 {
				return true
			}
		}
	}
	return false
}

func usageFromStream(result turnResult) envelope.Usage {
	if result.nanoCredits == nil && result.premium == nil {
		return envelope.UnreportedUsage()
	}
	var premium *float64
	if result.premium != nil {
		value := float64(*result.premium)
		premium = &value
	}
	return usageFromBilled(result.nanoCredits, premium, envelope.BilledStatusComplete, "session.usage_checkpoint/result")
}

func usageFromBilled(nano *int64, premium *float64, status, observed string) envelope.Usage {
	unit := envelope.BilledUnitAICredit
	amount := int64(0)
	if nano != nil {
		amount = *nano
	} else {
		unit = envelope.BilledUnitPremiumRequest
	}
	return envelope.Usage{
		Availability:   envelope.UsageUnreported,
		Billing:        envelope.Billing{Mode: envelope.BillingCredits, Evidence: envelope.EvidenceUsageReport, Observed: observed},
		ProviderBilled: &envelope.ProviderBilled{Unit: unit, NanoAmount: amount, Status: status, PremiumRequestCost: premium},
	}
}

func rawJSONString(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

func toolShellID(raw json.RawMessage) string {
	if encoded := rawJSONString(raw); encoded != "" {
		raw = json.RawMessage(encoded)
	}
	var arguments struct {
		ShellID json.RawMessage `json:"shellId"`
	}
	if json.Unmarshal(raw, &arguments) != nil {
		return ""
	}
	return rawJSONString(arguments.ShellID)
}

func parseJSONL(data []byte, roster map[string]bool) turnResult {
	var result turnResult
	bashCalls := make(map[string]bool)
	bashShells := make(map[string]bool)
	s := bufio.NewScanner(bytes.NewReader(data))
	s.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for s.Scan() {
		line := bytes.TrimSpace(s.Bytes())
		if len(line) == 0 {
			continue
		}
		var frame struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(line, &frame) != nil {
			continue
		}
		switch frame.Type {
		case "assistant.message":
			var data struct {
				Content string `json:"content"`
			}
			if json.Unmarshal(frame.Data, &data) == nil {
				result.lastMessage = data.Content
			}
		case "model.call_final_result":
			var data struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(frame.Data, &data) == nil && data.Model != "" {
				result.model = data.Model
			}
		case "tool.execution_start":
			var data struct {
				ToolCallID json.RawMessage `json:"toolCallId"`
				ToolName   json.RawMessage `json:"toolName"`
				Arguments  json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(frame.Data, &data) != nil {
				if result.offRoster == "" {
					result.offRoster = "<unparseable>"
				}
				break
			}
			toolName := rawJSONString(data.ToolName)
			if toolName == "" {
				if result.offRoster == "" {
					result.offRoster = "<unparseable>"
				}
				break
			}
			toolCallID := rawJSONString(data.ToolCallID)
			shellID := toolShellID(data.Arguments)
			admitted := roster[toolName]
			if admitted && toolName == "read_bash" {
				admitted = bashShells[shellID]
			}
			if !admitted && result.offRoster == "" {
				result.offRoster = toolName
			}
			if admitted && toolName == "bash" && toolCallID != "" {
				bashCalls[toolCallID] = true
			}
		case "tool.execution_complete":
			var data struct {
				ToolCallID string `json:"toolCallId"`
				Result     struct {
					Content           json.RawMessage `json:"content"`
					StructuredContent struct {
						ShellID string `json:"shellId"`
					} `json:"structuredContent"`
				} `json:"result"`
			}
			if json.Unmarshal(frame.Data, &data) != nil {
				break
			}
			if text := rawJSONString(data.Result.Content); text != "" {
				result.outputs = append(result.outputs, text)
			}
			if bashCalls[data.ToolCallID] && data.Result.StructuredContent.ShellID != "" {
				bashShells[data.Result.StructuredContent.ShellID] = true
			}
		case "session.error":
			var data struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(frame.Data, &data) == nil && result.sessionErr == "" {
				result.sessionErr = data.Message
			}
		case "session.usage_checkpoint":
			var data struct {
				TotalNanoAiu         *int64 `json:"totalNanoAiu"`
				TotalPremiumRequests *int64 `json:"totalPremiumRequests"`
			}
			if json.Unmarshal(frame.Data, &data) == nil {
				result.nanoCredits, result.premium = data.TotalNanoAiu, data.TotalPremiumRequests
			}
		case "result":
			var data struct {
				SessionID string `json:"sessionId"`
				Usage     struct {
					PremiumRequests *int64 `json:"premiumRequests"`
				} `json:"usage"`
			}
			if json.Unmarshal(line, &data) == nil {
				if data.SessionID != "" {
					result.sessionID = data.SessionID
				}
				if data.Usage.PremiumRequests != nil {
					result.premium = data.Usage.PremiumRequests
				}
			}
		}
	}
	if s.Err() != nil && result.offRoster == "" {
		result.offRoster = "<unparseable>"
	}
	return result
}

func (d *Driver) finish(e *driver.Engagement, started, ended time.Time, result turnResult, usage envelope.Usage, runErr error, stderr string, fallback *envelope.Continuation) (*envelope.Envelope, error) {
	continuation := continuationFor(result.sessionID, fallback)
	continuationPtr := &continuation
	if result.offRoster != "" {
		return d.failureWithPayload(e, started, ended, "driver_contract_violation", fmt.Sprintf("copilot roster gate failed: tool %q is outside %s", result.offRoster, d.rosterGateValue()), result, continuationPtr), nil
	}
	if result.sessionErr != "" {
		code := "seat_unavailable"
		if isAuthenticationFailure(result.sessionErr) {
			code = signin.Code
		}
		return d.failureWithPayload(e, started, ended, code, seatMessage(result.sessionErr), result, continuationPtr), nil
	}
	if runErr != nil {
		if signin.IsLoginURLError(runErr) {
			return d.failureWithPayload(e, started, ended, signin.Code, signin.Message, result, continuationPtr), nil
		}
		message := strings.TrimSpace(stderr)
		lower := strings.ToLower(message)
		switch {
		case strings.HasPrefix(message, "Error: No authentication information found."), strings.Contains(lower, "401"):
			return d.failureWithPayload(e, started, ended, signin.Code, "Copilot is not signed in; run `copilot login`", result, continuationPtr), nil
		case fallback != nil && strings.Contains(message, "No session, task, or name matched"):
			return d.failureWithPayload(e, started, ended, "resume_severed", "copilot: "+message, result, continuationPtr), nil
		case containsQuota(message):
			return d.failureWithPayload(e, started, ended, "seat_unavailable", "Copilot quota or credit cap prevented this turn: "+message, result, continuationPtr), nil
		default:
			if message == "" {
				message = runErr.Error()
			}
			return d.failureWithPayload(e, started, ended, "provider_invocation_failed", "copilot: "+message, result, continuationPtr), nil
		}
	}
	if result.lastMessage == "" {
		return d.failure(e, started, ended, "capture_failed", "copilot JSONL stream contained no assistant.message content", continuationPtr), nil
	}
	ref, err := blob.Write(d.cfg.BlobRoot, []byte(result.lastMessage))
	if err != nil {
		return d.failure(e, started, ended, "capture_failed", fmt.Sprintf("copilot: archive final assistant message: %v", err), continuationPtr), nil
	}
	model := envelope.UnverifiedModel(e.ModelRequested)
	if result.model != "" {
		observed, source := result.model, "model.call_final_result"
		verification := envelope.Observed
		if e.ModelRequested != "" && e.ModelRequested != autoModel && observed != e.ModelRequested {
			verification = envelope.Mismatch
		}
		model = envelope.Model{Requested: e.ModelRequested, Observed: &observed, Verification: verification, Source: &source}
	}
	return &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn, Seat: string(d.Seat()), DriverTier: string(d.Tier()), Status: envelope.StatusSuccess, Continuation: continuation, Model: model, Usage: usage, Response: &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}, StartedAt: started.Format(time.RFC3339), EndedAt: ended.Format(time.RFC3339)}, nil
}

const autoModel = "auto"

func continuationFor(sessionID string, fallback *envelope.Continuation) envelope.Continuation {
	if sessionID != "" {
		return envelope.Continuation{Kind: "session", ID: &sessionID, Scope: envelope.ScopeAnySession}
	}
	if fallback != nil {
		return *fallback
	}
	return envelope.NoneContinuation()
}

func (d *Driver) failure(e *driver.Engagement, started, ended time.Time, code, message string, continuation *envelope.Continuation) *envelope.Envelope {
	return d.failureWithPayload(e, started, ended, code, message, turnResult{}, continuation)
}

func (d *Driver) failureWithPayload(e *driver.Engagement, started, ended time.Time, code, message string, result turnResult, continuation *envelope.Continuation) *envelope.Envelope {
	model := envelope.UnverifiedModel(e.ModelRequested)
	if result.model != "" {
		observed, source := result.model, "model.call_final_result"
		model = envelope.Model{Requested: e.ModelRequested, Observed: &observed, Verification: envelope.Observed, Source: &source}
	}
	env := &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn, Seat: string(d.Seat()), DriverTier: string(d.Tier()), Status: envelope.StatusError, Continuation: continuationFor("", continuation), Model: model, Usage: envelope.CaptureFailedUsage(), Error: &envelope.Error{Code: code, Message: message}, StartedAt: started.Format(time.RFC3339), EndedAt: ended.Format(time.RFC3339)}
	if result.lastMessage != "" {
		if ref, err := blob.Write(d.cfg.BlobRoot, []byte(result.lastMessage)); err == nil {
			env.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
		}
	}
	return env
}

func seatMessage(message string) string {
	if isAuthenticationFailure(message) {
		return "Copilot is not signed in; run `copilot login`"
	}
	lower := strings.ToLower(message)
	if strings.Contains(lower, "quota") || strings.Contains(lower, "credit") {
		return "Copilot quota or credit cap prevented this turn: " + message
	}
	return "Copilot session error: " + message
}

func isAuthenticationFailure(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "authentication") || strings.Contains(lower, "401")
}

func containsQuota(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "quota") || strings.Contains(lower, "credit")
}

func newUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hex := hex.EncodeToString(b)
	return hex[:8] + "-" + hex[8:12] + "-" + hex[12:16] + "-" + hex[16:20] + "-" + hex[20:], nil
}
