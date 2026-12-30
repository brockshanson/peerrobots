// Package doctor reports bounded local installation and OAuth evidence.
// Ready is local testimony, never token validity or provider availability.
package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
	"github.com/peerrobots/peerrobots/internal/peer/denygate"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/pricing"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
	"github.com/peerrobots/peerrobots/internal/peer/setup"
	"github.com/peerrobots/peerrobots/internal/peer/version"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

type Seat struct {
	Seat       string `json:"seat"`
	Status     string `json:"status"`
	Executable string `json:"executable"`
	Version    string `json:"version"`
	Source     string `json:"source"`
	Note       string `json:"note"`
	Fix        string `json:"fix"`
	// ClaimsUnmeasured qualifies a ready status when the installed binary is
	// not the version whose fence claims were measured. Readiness remains local
	// OAuth evidence; this field prevents that evidence from looking like a
	// measured fence.
	ClaimsUnmeasured bool `json:"claims_unmeasured"`
	// Warning is a specific local finding. It is separate from Caveat so a
	// runnable remedy never has to be recovered from diagnostic prose.
	Warning    string `json:"warning"`
	SandboxFix string `json:"-"`
	SandboxWhy string `json:"-"`
	// HonorReason names a collapsed Gemini fence class, not every warning.
	HonorReason string `json:"honor_reason"`
	// Caveat limits what the reported local evidence can establish. It is not
	// itself a remediation or a readiness failure.
	Caveat    string     `json:"caveat"`
	SelfCheck *SelfCheck `json:"self_check,omitempty"`
}

type SelfCheck struct {
	Checked    []string  `json:"checked"`
	Jobs       []string  `json:"jobs"`
	NotCovered []string  `json:"not_covered"`
	CheckedAt  time.Time `json:"checked_at"`
	Problem    string    `json:"problem"`
	Note       string    `json:"note,omitempty"`
}
type Report struct {
	Schema        string          `json:"schema"`
	Ready         bool            `json:"ready"`
	Platform      string          `json:"platform"`
	PlatformNote  string          `json:"platform_note"`
	Seats         []Seat          `json:"seats"`
	StartDenyGate denygate.Status `json:"start_deny_gate"`
	// RateNotices announces list-price rows that have expired or soon will,
	// so result estimates going null (estimate_withheld: rates_expired) is
	// never a surprise. It never changes Ready: estimates are a convenience.
	RateNotices  []pricing.RateNotice `json:"rate_notices"`
	PeerWarnings []PeerWarning        `json:"peer_warnings"`
	// GitWarning is also the end of PlatformNote, which JSON readers see.
	GitWarning string `json:"-"`
}

type PeerWarning struct {
	Surface       string `json:"surface"`
	ConfigPath    string `json:"config_path"`
	Executable    string `json:"executable"`
	Version       string `json:"version"`
	CLIExecutable string `json:"cli_executable"`
	CLIVersion    string `json:"cli_version"`
	Comparison    string `json:"comparison"`
	Reason        string `json:"reason"`
}

type Dependencies struct {
	Getenv   func(string) string
	Environ  func() []string
	Home     func() (string, error)
	LookPath func(string) (string, error)
	ReadFile func(string) ([]byte, error)
	// Roster is an optional test seam. Nil uses the public seat registry;
	// an explicit slice permits a single seat's local evidence to be tested
	// without inventing parallel production rosters.
	Roster      []string
	Probe       func(context.Context, string, ...string) (string, error)
	ProbeScoped func(context.Context, []string, string, ...string) (string, error)
	// ProbeEnv runs a probe with extra environment entries. When nil it is
	// ProbeEnv for the real Probe, or the injected Probe (extra ignored) so a
	// test that stubs Probe never reaches a real binary.
	ProbeEnv func(context.Context, []string, string, ...string) (string, error)
	// LoginUser resolves USER for the claude probe; defaults to
	// envallow.LoginUser over Getenv.
	LoginUser func() (string, error)
	Stat      func(string) (os.FileInfo, error)
	// ConfigStat is separate from Stat because OAuth fixtures intentionally
	// constrain Stat to the token path; registration discovery reads config.
	ConfigStat     func(string) (os.FileInfo, error)
	PeerCLIPath    func() (string, error)
	PeerCLIVersion string
	Platform       string
	// WSLInfo is injectable so doctor wording is testable off WSL.
	WSLInfo func() wsl.Info
	// Now is the clock rate notices are judged by; defaults to time.Now.
	Now func() time.Time
	// GeminiFence runs gemini's spawn-time fence rehearsal, the check ask
	// runs before it claims anything. Defaults to the shipped driver's
	// RehearseFence: local only, no model call.
	// realHome is the home doctor already resolved for the OAuth check ("" if
	// none), so the rehearsal links auth from the same profile.
	GeminiFence         func(realHome string) gemini.FenceCheck
	GeminiSignIn        func(context.Context, string, string) error
	GeminiKeychainProbe func(context.Context, []string, string) error
	LinuxSetup          func() setup.AppArmorEnv
	CodexSandbox        func() (blocked bool, fix string)
	AgyUncovered        func(agyPath string) (uncovered bool, fix string)
	ClaudeBlocked       func() (why, fix string)
	NestedBlocked       func(program string) error
	HireGit             func(context.Context) error
}

// RehearsalTimeout bounds gemini's spawn-time fence rehearsal in doctor.
const RehearsalTimeout = 10 * time.Second

func defaults(d Dependencies) Dependencies {
	probeWasNil := d.Probe == nil
	if d.Getenv == nil {
		d.Getenv = os.Getenv
	}
	if d.Environ == nil {
		d.Environ = os.Environ
	}
	if d.Home == nil {
		d.Home = os.UserHomeDir
	}
	if d.LookPath == nil {
		d.LookPath = exec.LookPath
	}
	if d.ReadFile == nil {
		d.ReadFile = os.ReadFile
	}
	if d.ProbeEnv == nil {
		if d.Probe == nil {
			d.ProbeEnv = ProbeEnv
		} else {
			probe := d.Probe
			d.ProbeEnv = func(ctx context.Context, _ []string, path string, args ...string) (string, error) {
				return probe(ctx, path, args...)
			}
		}
	}
	if d.Probe == nil {
		environ := d.Environ
		d.Probe = func(ctx context.Context, path string, args ...string) (string, error) {
			return ProbeWithEnv(ctx, envallow.VersionProbe(environ()), path, args...)
		}
	}
	if d.ProbeScoped == nil {
		if probeWasNil {
			d.ProbeScoped = ProbeWithEnv
		} else {
			probe := d.Probe
			d.ProbeScoped = func(ctx context.Context, _ []string, path string, args ...string) (string, error) {
				return probe(ctx, path, args...)
			}
		}
	}
	if d.LinuxSetup == nil {
		d.LinuxSetup = func() setup.AppArmorEnv { return setup.DefaultAppArmorEnv(runtime.GOOS) }
	}
	linuxSetup := d.LinuxSetup
	if d.CodexSandbox == nil {
		d.CodexSandbox = func() (bool, string) { return false, "" }
		if probeWasNil {
			d.CodexSandbox = func() (bool, string) { return setup.SandboxBlocked(linuxSetup(), peerSetupPath()) }
		}
	}
	if d.NestedBlocked == nil {
		d.NestedBlocked = func(string) error { return nil }
		if probeWasNil && runtime.GOOS == "linux" {
			d.NestedBlocked = outerfence.NestingProblem
		}
	}
	if d.ClaudeBlocked == nil {
		d.ClaudeBlocked = func() (string, string) { return "", "" }
		if probeWasNil {
			d.ClaudeBlocked = func() (string, string) {
				return setup.ClaudeBlocked(linuxSetup(), peerSetupPath())
			}
		}
	}
	if d.AgyUncovered == nil {
		d.AgyUncovered = func(string) (bool, string) { return false, "" }
		if probeWasNil {
			d.AgyUncovered = func(agy string) (bool, string) {
				return setup.AgyUncovered(linuxSetup(), agy, peerSetupPath())
			}
		}
	}
	if d.HireGit == nil {
		d.HireGit = func(context.Context) error { return nil }
		if probeWasNil {
			d.HireGit = func(ctx context.Context) error { return worktree.CheckCaptureGit(ctx, os.TempDir()) }
		}
	}
	if d.LoginUser == nil {
		getenv := d.Getenv
		d.LoginUser = func() (string, error) { return envallow.LoginUser(getenv) }
	}
	if d.Stat == nil {
		d.Stat = os.Stat
	}
	if d.ConfigStat == nil {
		d.ConfigStat = os.Stat
	}
	if d.PeerCLIPath == nil {
		d.PeerCLIPath = os.Executable
	}
	if d.PeerCLIVersion == "" {
		d.PeerCLIVersion = buildinfo.NewReport().Version
	}
	if d.Platform == "" {
		d.Platform = runtime.GOOS
	}
	if d.WSLInfo == nil {
		d.WSLInfo = wsl.Current
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.GeminiFence == nil {
		getenv := d.Getenv
		d.GeminiFence = func(realHome string) gemini.FenceCheck {
			drv := gemini.New(gemini.Config{Getenv: getenv, Stderr: io.Discard, WorkspaceWrite: true, OwnFence: true,
				NestProber: gemini.DefaultNestProber, RealHome: realHome})
			// The rehearsal's sandbox-exec probes carry no deadline of their
			// own; doctor (and MCP peer_doctor) must stay bounded, so a hung
			// probe reads as a failed check rather than a hung doctor.
			result := make(chan gemini.FenceCheck, 1)
			go func() { result <- drv.RehearseFence() }()
			select {
			case c := <-result:
				return c
			case <-time.After(RehearsalTimeout):
				return gemini.FenceCheck{Reason: fmt.Sprintf("the fence rehearsal did not finish within %s", RehearsalTimeout)}
			}
		}
	}
	if d.GeminiSignIn == nil {
		d.GeminiSignIn = func(ctx context.Context, realHome, version string) error {
			return gemini.CredentialDescriptorPresentWithKeychainProbe(ctx, realHome, d.Platform, version, d.GeminiKeychainProbe)
		}
	}
	return d
}

var doctorVersion = regexp.MustCompile(`^(?:codex-cli |codex |v)?([0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.-]+)?)(?: \(Claude Code\))?$`)
var safeUnparseableVersion = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._+]*-[A-Za-z0-9._+-]+$`)

func SafeVersion(raw string) string {
	raw = strings.TrimSpace(raw)
	m := doctorVersion.FindStringSubmatch(raw)
	if len(m) == 0 {
		// A narrow version-shaped sentinel; never relay arbitrary vendor output.
		if fields := strings.Fields(raw); len(fields) == 1 && safeUnparseableVersion.MatchString(fields[0]) {
			return "unparseable"
		}
		if fields := strings.Fields(raw); len(fields) == 2 && (fields[0] == "codex-cli" || fields[0] == "codex") && safeUnparseableVersion.MatchString(fields[1]) {
			return "unparseable"
		}
		if fields := strings.Fields(raw); len(fields) == 3 && fields[1] == "(Claude" && fields[2] == "Code)" && safeUnparseableVersion.MatchString(fields[0]) {
			return "unparseable"
		}
		return ""
	}
	return m[1]
}

func withEnvValue(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		actual, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(actual, name) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, name+"="+value)
}

// The driver uses os.UserHomeDir for OAuth custody, including USERPROFILE
// on Windows. Keep the resolver injectable so offline fixtures can prove
// native-profile selection without reading the operator's home.
func Collect(ctx context.Context, deps Dependencies) Report {
	deps = defaults(deps)
	wslInfo := deps.WSLInfo()
	nativeHome := deps.Home
	homeResolved := false
	homePath := ""
	var homeErr error
	resolveHome := func() (string, error) {
		if !homeResolved {
			homePath, homeErr = nativeHome()
			homeResolved = true
		}
		return homePath, homeErr
	}
	deps.Home = resolveHome
	probeOutput := func(run func(context.Context) (string, error)) (string, error) {
		probeCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
		defer cancel()
		raw, err := run(probeCtx)
		if probeCtx.Err() != nil {
			return "", probeCtx.Err()
		}
		if len(raw) > CaptureBytes {
			return "", fmt.Errorf("status output too large")
		}
		return strings.TrimSpace(raw), err
	}
	probeEnv := func(extra []string, path string, args ...string) (string, error) {
		return probeOutput(func(probeCtx context.Context) (string, error) {
			if extra == nil {
				return deps.Probe(probeCtx, path, args...)
			}
			return deps.ProbeEnv(probeCtx, extra, path, args...)
		})
	}
	probe := func(path string, args ...string) (string, error) { return probeEnv(nil, path, args...) }
	probeScoped := func(env []string, path string, args ...string) (string, error) {
		return probeOutput(func(probeCtx context.Context) (string, error) {
			return deps.ProbeScoped(probeCtx, env, path, args...)
		})
	}
	roster := deps.Roster
	if roster == nil {
		roster = seats.Default().Names()
	}
	r := Report{Schema: "doctor.v1", Platform: platformDetail(deps.Platform, wslInfo), PlatformNote: platformNote(deps.Platform, wslInfo),
		Seats: make([]Seat, 0, len(roster)), StartDenyGate: denygate.Inspect("")}
	r.PeerWarnings = registeredPeerWarnings(deps, probe)
	gitCtx, cancelGit := context.WithTimeout(ctx, ProbeTimeout)
	if err := deps.HireGit(gitCtx); err != nil {
		r.GitWarning = "peer hire can't start: " + strings.TrimPrefix(err.Error(), "worktree: ")
		r.PlatformNote = strings.TrimSpace(r.PlatformNote + " " + r.GitWarning)
	}
	cancelGit()
	installed := 0
	allReady := true
	for _, seat := range roster {
		s := Seat{Seat: seat, Status: "not installed", Note: "executable not found", Fix: "peer help install"}
		var setupVersionErr error
		var geminiFence gemini.FenceCheck
		setupProbe := func(path string, args ...string) (string, error) {
			raw, err := probe(path, args...)
			if len(args) == 1 && args[0] == "--version" {
				setupVersionErr = err
			}
			return raw, err
		}
		geminiOAuthEvidence := false
		geminiProvisioningCaveat := false
		if seat == "codex" {
			s.Fix = "npm install -g @openai/codex"
		}
		if seat == "claude" {
			s.Fix = "npm install -g @anthropic-ai/claude-code"
		}
		if seat == "copilot" {
			s.Fix = copilot.CopilotInstallFix
			s.Executable, s.Version, s.Note = copilot.DetectCopilotForSetupWithProbe(deps.Getenv, deps.LookPath, setupProbe)
		} else if seat == "gemini" {
			s.Fix = InstallCommand(deps.Platform)
			agyEvidence := gemini.DetectAgyForSetupEvidenceWithProbeForPlatform(deps.Getenv, deps.LookPath, setupProbe, deps.Platform)
			s.Executable, s.Version, s.Note, s.Source = agyEvidence.Path, agyEvidence.Version, agyEvidence.Note, agyEvidence.Source
			if s.Version != "" {
				safeVersion := SafeVersion(s.Version)
				if safeVersion == "" {
					s.Version = ""
					s.Note = "agy version output was not recognized; measured-version disclosure unavailable"
				} else {
					s.Version = safeVersion
					if safeVersion == "unparseable" {
						s.Note = ""
					}
				}
			}
			if s.Executable == "" {
				s.Note += "; installation fix opens official installer instructions"
			}
			if s.Executable == "" && deps.Getenv("PEER_AGY_BIN") != "" {
				s.Fix = "unset PEER_AGY_BIN"
			}
		} else {
			saved := seatpaths.Saved(seat, deps.Getenv)
			p, err := deps.LookPath(seatpaths.Command(seat, deps.Getenv))
			if err == nil {
				s.Executable = p
			}
			if saved != "" {
				s.Source = fmt.Sprintf("from seat-paths.json (%s)", saved)
			} else {
				s.Source = "from PATH"
			}
		}
		if stored := seatpaths.Stored(seatstore.PathName(seat), deps.Getenv); stored != "" && (seat != "gemini" || deps.Getenv("PEER_AGY_BIN") == "") {
			s.Source = "seat store"
			if _, _, err := seatstore.CheckSelected(stored); err != nil {
				s.Status, s.Version = "not ready", ""
				s.Note = err.Error()
				s.Fix = "peer seat upgrade " + seat
				allReady = false
				r.Seats = append(r.Seats, s)
				continue
			}
		}
		if s.Executable != "" && deps.Platform == "linux" && wslInfo.Detected {
			resolved, err := filepath.EvalSymlinks(s.Executable)
			if err == nil {
				if refusal := driver.RefuseWindowsSideSeatBinary(seat, resolved, wslInfo); refusal != nil {
					s.Status = "not installed"
					s.Version = ""
					s.Note = seatRefusalNote(refusal)
					s.Fix = "install the Linux build inside the distro"
					allReady = false
					r.Seats = append(r.Seats, s)
					continue
				}
			} else if refusal := driver.RefuseWindowsSideSeatBinary(seat, s.Executable, wslInfo); refusal != nil {
				s.Status = "not installed"
				s.Version = ""
				s.Note = seatRefusalNote(refusal)
				s.Fix = "install the Linux build inside the distro"
				allReady = false
				r.Seats = append(r.Seats, s)
				continue
			}
		}
		if s.Executable != "" {
			installed++
			s.Status = "unknown"
			s.Fix = ShellCommand(deps.Platform, s.Executable, "login")
			switch seat {
			case "codex":
				version, err := probe(s.Executable, "--version")
				if errors.Is(err, context.DeadlineExceeded) {
					setVersionProbeTimeout(&s, deps.Platform)
					break
				}
				if err == nil {
					s.Version = SafeVersion(version)
				}
				drift := codex.CheckCodexVersionFor(s.Version, deps.Platform)
				measuredVer, measuredDate, measuredPlatform := codex.MeasurementFor(deps.Platform)
				s.ClaimsUnmeasured = drift.Absent || drift.Drifted
				if drift.Absent || drift.Drifted {
					s.Note = formatSeatDrift(seatDriftSpec{
						product:          "codex-cli",
						installed:        drift.Installed,
						measured:         measuredVer,
						date:             measuredDate,
						measuredPlatform: measuredPlatform,
						absent:           drift.Absent,
						drifted:          drift.Drifted,
						claimsEffect:     codex.ClaimsEffect(deps.Platform),
					})
				} else {
					s.Note = drift.DriftMessage()
				}
				codexHome := deps.Getenv("CODEX_HOME")
				if codexHome == "" {
					if home, homeErr := resolveHome(); homeErr == nil && home != "" {
						codexHome = filepath.Join(home, ".codex")
					}
				}
				status, err := probeScoped(codex.ScopedEnv(deps.Environ(), codexHome), s.Executable, "login", "status")
				if err == nil && status == "Logged in using ChatGPT" {
					s.Status = "ready"
				}
				if exitOne(err) && status == "Not logged in" {
					s.Status = "not signed in"
				}
				noteSignInTimeout(&s, err)
				if blocked, fix := deps.CodexSandbox(); blocked && deps.Platform == "linux" {
					s.Warning = "Codex can't run commands here: Ubuntu stops its sandbox from starting. To allow it: " + strings.ReplaceAll(fix, "\n", " && ")
					s.SandboxFix = fix
				}
			case "claude":
				s.Note = ""
				s.Fix = ShellCommand(deps.Platform, s.Executable, "auth", "login")
				version, err := probe(s.Executable, "--version")
				if errors.Is(err, context.DeadlineExceeded) {
					setVersionProbeTimeout(&s, deps.Platform)
					break
				}
				if err == nil {
					s.Version = SafeVersion(version)
				}
				drift := claude.CheckClaudeVersionFor(s.Version, deps.Platform)
				measuredVer, measuredDate, measuredPlatform := claude.MeasurementFor(deps.Platform)
				s.ClaimsUnmeasured = drift.Absent || drift.Drifted
				if drift.Absent || drift.Drifted {
					s.Note = formatSeatDrift(seatDriftSpec{
						product:          "claude CLI",
						installed:        drift.Installed,
						measured:         measuredVer,
						date:             measuredDate,
						measuredPlatform: measuredPlatform,
						absent:           drift.Absent,
						drifted:          drift.Drifted,
						claimsEffect:     "fence claims stand unchanged",
					})
				}
				// the CLI finds its darwin keychain login under
				// USER, so a scrubbed env reads as signed out. Derive it from the
				// uid as the seat spawn does; if even that fails, say so rather
				// than send the user to re-authenticate.
				scopedEnv := deps.Environ()
				if deps.Getenv("USER") == "" {
					u, uerr := deps.LoginUser()
					if uerr != nil {
						s.Note = joinDoctorNote(s.Note, envallow.ErrUserUnknown.Error()+"; the claude CLI looks up its login under USER")
						s.Fix = "set USER to your login name"
						break
					}
					scopedEnv = withEnvValue(scopedEnv, "USER", u)
				}
				status, err := probeScoped(claude.ScopedEnv(scopedEnv), s.Executable, "auth", "status")
				var auth struct {
					LoggedIn   *bool  `json:"loggedIn"`
					AuthMethod string `json:"authMethod"`
				}
				noteSignInTimeout(&s, err)
				// Exit 1 is the documented signed-out status; anything else stays unknown.
				if (err == nil || exitOne(err)) && json.Unmarshal([]byte(status), &auth) == nil && auth.LoggedIn != nil {
					if !*auth.LoggedIn {
						s.Status = "not signed in"
					} else if err == nil && (auth.AuthMethod == "claude.ai" || auth.AuthMethod == "oauth_token") {
						s.Status = "ready"
					}
				}
				if why, fix := deps.ClaudeBlocked(); why != "" && deps.Platform == "linux" {
					s.Warning, s.SandboxWhy, s.SandboxFix = why+" "+fix, why, fix
					if s.Status == "ready" {
						s.Status = "not ready"
						s.Fix = fix
					}
				}
			case "copilot":
				if errors.Is(setupVersionErr, context.DeadlineExceeded) {
					setVersionProbeTimeout(&s, deps.Platform)
					break
				}
				drift := copilot.CheckCopilotVersion(s.Version)
				measuredVer, measuredDate, measuredPlatform := copilot.Measurement()
				s.ClaimsUnmeasured = drift.Absent || drift.Drifted
				if drift.Absent || drift.Drifted {
					s.Note = formatSeatDrift(seatDriftSpec{
						product:          "copilot",
						installed:        drift.Installed,
						measured:         measuredVer,
						date:             measuredDate,
						measuredPlatform: measuredPlatform,
						absent:           drift.Absent,
						drifted:          drift.Drifted,
						claimsEffect:     "fence limits count as not enforced until this version is measured",
					})
				} else {
					s.Note = ""
				}
				s.Fix = ShellCommand(deps.Platform, s.Executable, []string{"login"}...)
				// Linux keeps the narrower, privacy-first behaviour (PeerRobots
				// lane R, TestCollectCopilotLinuxDoesNotInspectCredentialConfig):
				// no Home()/config read for a roster that only asks about
				// copilot. Lane X's zero-quota status-verb preflight below is
				// real, tested capability (TestCollectCopilotWithoutStatusVerb*)
				// but it fundamentally reads local login config/keychain state,
				// which is exactly what the Linux guard forbids — reconciling
				// that is a product decision, not a merge mechanics one; see the
				// integration report. darwin and any other non-Linux platform
				// get the fuller preflight.
				if deps.Platform == "linux" {
					s.Status = "unknown"
					s.Note = joinDoctorNote(s.Note, "Copilot sign-in is checked only when the provider starts; peer does not inspect credential config")
					break
				}
				home, homeErr := resolveHome()
				if homeErr != nil || home == "" {
					s.Note = joinDoctorNote(s.Note, "Copilot local login config could not be located")
					break
				}
				configPath := copilotConfigPath(deps.Getenv, home)
				configSignedIn, storedToken, credential, configKnown := copilotConfigEvidence(deps.ReadFile, configPath)
				if !configKnown {
					s.Note = joinDoctorNote(s.Note, "Copilot local login config is malformed or unreadable")
					break
				}
				// The driver copies config.json to the root of its private HOME.
				// Its source config directory is the no-write doctor analogue of
				// that HOME, so status sees the same config rather than a system
				// keyring or ambient COPILOT_HOME.
				scopedEnv := copilot.ScopedStatusEnv(deps.Environ(), filepath.Dir(configPath), filepath.Dir(s.Executable))
				help, err := probeScoped(scopedEnv, s.Executable, "--help", "--no-auto-update")
				if err != nil {
					noteSignInTimeout(&s, err)
					s.Note = joinDoctorNote(s.Note, "Copilot help could not be inspected for a zero-quota sign-in status verb")
					break
				}
				if !copilot.HasStatusVerb(help) {
					switch {
					case !configSignedIn:
						s.Status = "not signed in"
						s.Note = joinDoctorNote(s.Note, "Copilot local login config names no signed-in user")
					case deps.Platform == "darwin":
						security, securityErr := deps.LookPath("security")
						if securityErr != nil {
							s.Status = "not signed in"
							s.Note = joinDoctorNote(s.Note, "Copilot's copilot-cli keychain item could not be checked in the scoped environment")
							break
						}
						// A seat's home links the login keychain; doctor writes no such link.
						keychainEnv := append(slices.Clone(scopedEnv), "HOME="+home)
						if _, securityErr := probeScoped(keychainEnv, security, "find-generic-password", "-s", "copilot-cli"); securityErr != nil {
							if errors.Is(securityErr, context.DeadlineExceeded) {
								noteSignInTimeout(&s, securityErr)
								break
							}
							s.Status = "not signed in"
							s.Note = joinDoctorNote(s.Note, "Copilot's copilot-cli keychain item is not visible in the scoped environment")
							break
						}
						s.Status = "ready"
					case deps.Platform == "windows" && !storedToken:
						lookup, args := copilot.WindowsCredentialLookup(credential)
						listing, lookupErr := probeScoped(scopedEnv, lookup, args...)
						if errors.Is(lookupErr, context.DeadlineExceeded) {
							noteSignInTimeout(&s, lookupErr)
							break
						}
						if lookupErr != nil {
							s.Note = joinDoctorNote(s.Note, "Windows Credential Manager could not be checked for Copilot's login")
							break
						}
						if !copilot.WindowsCredentialListed(listing, credential) {
							s.Status = "not signed in"
							s.Note = joinDoctorNote(s.Note, "Windows Credential Manager lists no copilot-cli entry for Copilot's last login")
							break
						}
						s.Status = "ready"
					case !storedToken:
						s.Status = "not signed in"
						s.Note = joinDoctorNote(s.Note, "Copilot's token may be only in the system keyring; peer's private home cannot use it")
					default:
						s.Status = "ready"
					}
					s.Note = joinDoctorNote(s.Note, "Copilot exposes no zero-quota sign-in status verb; sign-in was not probed, using staged offline login config/keychain evidence")
					break
				}
				status, statusErr := probeScoped(scopedEnv, s.Executable, "status", "--no-auto-update")
				noteSignInTimeout(&s, statusErr)
				lower := strings.ToLower(status)
				switch {
				case strings.Contains(lower, "not signed"), strings.Contains(lower, "not logged"), strings.Contains(lower, "unauthenticated"):
					s.Status = "not signed in"
				case statusErr == nil && (strings.Contains(lower, "signed in") || strings.Contains(lower, "logged in")) && configSignedIn:
					s.Status = "ready"
				case statusErr == nil && (strings.Contains(lower, "signed in") || strings.Contains(lower, "logged in")):
					s.Note = joinDoctorNote(s.Note, "Copilot status reported signed in but staged offline login config is absent")
				default:
					s.Note = joinDoctorNote(s.Note, "Copilot sign-in status was unavailable or unrecognised")
				}
			case "gemini":
				if errors.Is(setupVersionErr, context.DeadlineExceeded) {
					setVersionProbeTimeout(&s, deps.Platform)
					break
				}
				s.Fix = ""
				signInFix := "sign in: run " + ShellCommand(deps.Platform, s.Executable) + " and complete the login"
				geminiHome := ""
				if home, err := resolveHome(); err == nil && home != "" {
					geminiHome = home
					preflightCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
					preflightErr := deps.GeminiSignIn(preflightCtx, home, s.Version)
					if preflightCtx.Err() != nil {
						preflightErr = preflightCtx.Err()
					}
					cancel()
					geminiOAuthEvidence = preflightErr == nil
					if geminiOAuthEvidence {
						s.Status = "ready"
					} else {
						var signInErr *driver.SignInError
						if errors.As(preflightErr, &signInErr) && signInErr.Code == driver.SignInNotSignedIn {
							s.Status = "not signed in"
							if signInErr.Fix != "" {
								signInFix = signInErr.Fix + "\n" + signInFix
							}
						}
					}
				}
				drift := checkAgyVersionFor(s.Version, deps.Platform)
				s.ClaimsUnmeasured = drift.Absent || drift.Drifted
				geminiFence = deps.GeminiFence(geminiHome)
				ceiling := gemini.DeriveCeilingHonor(s.Version, deps.Platform, geminiFence)
				honorReason := ceiling.Reason
				if honorReason == "" && (ceiling.Gate != gemini.GateNone || drift.Drifted || drift.Absent) {
					honorReason = fence.ReasonUnmeasured
				}
				if honorReason != "" {
					if ceiling.Gate == gemini.GateSpawn {
						s.Status = "not ready"
					} else if ceiling.Gate == gemini.GatePlatform {
						s.Status = "unknown"
					}
					if isAgySetupDriftNote(s.Note, gemini.CheckAgyVersionFor(s.Version, deps.Platform)) {
						s.Note = ""
					}
					s.HonorReason = string(honorReason)
					measuredVer, measuredDate, measuredPlatform := gemini.MeasurementFor(deps.Platform)
					driftMsg := formatSeatDrift(seatDriftSpec{
						product:          "agy",
						installed:        drift.Installed,
						measured:         measuredVer,
						date:             measuredDate,
						measuredPlatform: measuredPlatform,
						absent:           drift.Absent,
						drifted:          drift.Drifted,
						claimsEffect:     "fence limits count as not enforced until this version is measured",
					})
					switch {
					case ceiling.Gate == gemini.GateSpawn:
						s.Warning = fmt.Sprintf("gemini's fence check failed on this machine; fence limits count as not enforced (%s)", s.HonorReason)
						if ceiling.Detail != "" {
							s.Warning += ": " + ceiling.Detail
						}
						s.Fix = "run peer help seats --why --json and fix the check gemini's how names"
					case ceiling.Gate == gemini.GatePlatform:
						s.Warning = fmt.Sprintf("gemini's fence is measured on %s only, not %s; fence limits count as not enforced (%s)",
							joinPlatformNames(gemini.EnforcedPlatforms(), "and"), fence.PlatformName(deps.Platform), s.HonorReason)
						s.Fix = fmt.Sprintf("use gemini on %s for an enforced fence; here treat its boundaries as unverified",
							joinPlatformNames(gemini.EnforcedPlatforms(), "or"))
					case ceiling.Gate == gemini.GateNone:
						var open []string
						claims := gemini.DeriveCeiling(s.Version, deps.Platform, geminiFence)
						for _, slat := range fence.AllSlats {
							if claims[slat].HonorReason == honorReason {
								open = append(open, string(slat))
							}
						}
						s.Warning = fmt.Sprintf("on %s, peer does not enforce gemini's limit on: %s (%s)",
							fence.PlatformName(deps.Platform), strings.Join(open, ", "), s.HonorReason)
						s.Fix = "run peer help seats --why for what each limit covers"
					case drift.Absent:
						s.Status = "unknown"
						geminiProvisioningCaveat = true
						s.Warning = fmt.Sprintf("%s (%s)", driftMsg, s.HonorReason)
						s.Fix = ""
					case drift.Newer:
						s.Warning = fmt.Sprintf("%s (%s)", driftMsg, s.HonorReason)
						s.Fix = ""
					default:
						geminiProvisioningCaveat = true
						s.Warning = fmt.Sprintf("%s (%s)", driftMsg, s.HonorReason)
						s.Fix = ""
					}
					if (ceiling.Gate == gemini.GateSpawn || ceiling.Gate == gemini.GatePlatform) && (drift.Drifted || drift.Absent) {
						geminiProvisioningCaveat = true
						s.Warning += "; " + driftMsg
					}
				}
				if !geminiOAuthEvidence {
					// A separate line keeps the sign-in command independently
					// runnable. Any preceding line is an operator instruction,
					// not shell syntax to splice before this command.
					if s.Fix == "" {
						s.Fix = signInFix
					} else {
						s.Fix += "\n" + signInFix
					}
				}
				if s.Executable != "" && s.Version != "" {
					models, err := probe(s.Executable, "models")
					switch available := parseAgyModelSlugs(models); {
					case err != nil || len(available) == 0:
						s.Note = joinDoctorNote(s.Note, "could not list agy models; the default model is unchecked")
					case !agyOffersModel(available, geminiRequestedModel(deps.Getenv)):
						previousFix := s.Fix
						if s.Warning != "" {
							s.Note = joinDoctorNote(s.Note, s.Warning)
						}
						s.Status = "not ready"
						model := geminiRequestedModel(deps.Getenv)
						s.Warning = fmt.Sprintf("agy does not offer the model peer requests for gemini (%s); `peer ask gemini` would fail at spawn", model)
						s.Fix = geminiModelFix(model, available)
						if previousFix != "" {
							s.Fix += "\n" + previousFix
						}
					}
				}
				if uncovered, fix := deps.AgyUncovered(s.Executable); uncovered {
					s.SandboxFix = fix
					why := "Gemini can't run commands here: Ubuntu stops the sandbox of " + s.Executable + ", which the AppArmor profile does not cover. To allow it: " + strings.ReplaceAll(fix, "\n", " && ")
					if s.Warning != "" {
						why = s.Warning + "; " + why
					}
					s.Warning = why
				}
			}
			if program, nests := map[string]string{"gemini": "Gemini", "copilot": "Copilot"}[seat]; nests && deps.Platform == "linux" {
				if err := deps.NestedBlocked(program); err != nil {
					s.Status, s.Warning, s.HonorReason, s.SandboxFix, s.Fix = "not ready", err.Error(), "", "", setup.ShellArg(peerSetupPath())+" ubuntu"
				}
			}
			if s.Status == "ready" {
				s.Fix = ""
			} else {
				allReady = false
			}
			if seat == "gemini" {
				if geminiFence.FrozenSHA256 != "" {
					s.Note = joinDoctorNote(s.Note, "SHA-256 of the frozen agy copy doctor rehearsed with "+geminiFence.FrozenSHA256)
				}
				s.Caveat = "credential descriptor presence only; token validity and provider availability unchecked"
				if !geminiOAuthEvidence {
					s.Caveat += "; no recognized offline OAuth signal"
				}
				if geminiProvisioningCaveat {
					s.Caveat += "; peer-setup does not provision agy"
				}
			} else if seat == "copilot" {
				s.Caveat = "zero-quota status evidence only; token validity and provider availability unchecked"
				if s.Status == "unknown" {
					s.Caveat += "; no recognized status signal, so provider legs are refused"
				}
			} else {
				s.Caveat = "local OAuth evidence only; token validity and provider availability unchecked"
				if s.Status == "unknown" {
					s.Caveat += "; no recognized offline OAuth signal"
				}
			}
			if deps.Platform == "linux" && wslInfo.Detected {
				if caveat := wslSeatCaveat(seat); caveat != "" {
					s.Caveat += caveat
				}
			}
			if s.Status == "ready" && s.Executable != "" && (deps.Platform == "linux" || deps.Platform == "windows") && (seat == "codex" || seat == "claude" || seat == "copilot") {
				s.Note = joinDoctorNote(s.Note, "runtime seat-integrity posture on this platform: detect changed seat bytes with SHA-256 verification before and after each provider run")
			}
		}
		r.Seats = append(r.Seats, s)
	}
	r.Ready = installed > 0 && allReady
	r.RateNotices = pricing.Notices(deps.Now())
	return r
}

func platformDetail(platform string, wslInfo wsl.Info) string {
	if platform == "linux" && wslInfo.Detected {
		return wslInfo.Detail()
	}
	return fence.PlatformName(platform)
}

func seatRefusalNote(err error) string {
	var refusal *driver.SeatBinaryError
	if errors.As(err, &refusal) {
		return refusal.ReasonText()
	}
	return strings.SplitN(err.Error(), "\nfix:", 2)[0]
}

func platformNote(platform string, wslInfo wsl.Info) string {
	if platform != "linux" || !wslInfo.Detected {
		return ""
	}
	note := "Peer refuses Windows-side seat binaries, removes WSL interop environment variables, and masks /run/WSL when that interop directory is reachable in peer-authored bubblewrap fences."
	if strings.Contains(wslInfo.InteropBinfmtFlags, "F") {
		note += " WSLInterop has binfmt F, so an /init bind would be ineffective and is not claimed as a guard."
	}
	return note + " Codex owns its Linux bubblewrap; peer cannot verify or modify Codex's internal binds."
}

func wslSeatCaveat(seat string) string {
	switch seat {
	case "codex":
		return "; WSL2: Codex owns its Linux bubblewrap, so peer cannot verify or modify its internal interop binds"
	case "claude":
		return "; WSL2: Claude launches without a peer-authored bubblewrap fence, so peer cannot claim WSL interop confinement"
	case "copilot":
		return "; WSL2: only workspace-write Copilot legs use peer's bubblewrap fence; ask has no peer-authored interop confinement"
	default:
		return ""
	}
}

func setVersionProbeTimeout(s *Seat, platform string) {
	s.Status = "unknown"
	s.Version = ""
	s.Note = fmt.Sprintf("%s did not answer --version within %s (launch approval pending or hung before main)", s.Seat, ProbeTimeout)
	s.Fix = ShellCommand(platform, s.Executable, "--version")
}

func noteSignInTimeout(s *Seat, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		s.Note = joinDoctorNote(s.Note, fmt.Sprintf("the sign-in check did not finish within %s; the machine may be busy, run peer doctor again", ProbeTimeout))
	}
}

func copilotConfigPath(getenv func(string) string, home string) string {
	if getenv != nil {
		if copilotHome := getenv("COPILOT_HOME"); copilotHome != "" {
			return filepath.Join(copilotHome, "config.json")
		}
	}
	return filepath.Join(home, ".copilot", "config.json")
}

func copilotConfigSignedIn(readFile func(string) ([]byte, error), path string) (signedIn, known bool) {
	signedIn, _, _, known = copilotConfigEvidence(readFile, path)
	return signedIn, known
}

func copilotConfigEvidence(readFile func(string) ([]byte, error), path string) (signedIn, storedToken bool, credential string, known bool) {
	raw, err := readFile(path)
	if os.IsNotExist(err) {
		return false, false, "", true
	}
	if err != nil || len(raw) > CaptureBytes {
		return false, false, "", false
	}
	lines := strings.Split(string(raw), "\n")
	for len(lines) > 0 {
		line := strings.TrimSpace(lines[0])
		if line == "" || strings.HasPrefix(line, "//") {
			lines = lines[1:]
			continue
		}
		break
	}
	var config struct {
		LoggedInUsers    json.RawMessage            `json:"loggedInUsers"`
		LastLoggedInUser json.RawMessage            `json:"lastLoggedInUser"`
		AuthTokens       map[string]json.RawMessage `json:"authTokens"`
	}
	if json.Unmarshal([]byte(strings.Join(lines, "\n")), &config) != nil {
		return false, false, "", false
	}
	var last struct{ Host, Login string }
	if len(config.LastLoggedInUser) > 0 && json.Unmarshal(config.LastLoggedInUser, &last) != nil {
		return false, false, "", false
	}
	prefix := last.Host + ":" + last.Login
	for key := range config.AuthTokens {
		if key == prefix || strings.HasPrefix(key, prefix+":") {
			storedToken = true
		}
	}
	listed := len(config.LoggedInUsers) > 0 && string(config.LoggedInUsers) != "null"
	return listed && last.Login != "", storedToken, copilot.WindowsCredentialTarget(config.LastLoggedInUser), true
}

func joinDoctorNote(existing, addition string) string {
	if existing == "" {
		return addition
	}
	return existing + "; " + addition
}

func geminiRequestedModel(getenv func(string) string) string {
	model, err := askseat.ResolveModel(askseat.ModelOptions{
		Seat: "gemini", Getenv: getenv, Default: gemini.DefaultModel,
	})
	if err == nil {
		return model
	}
	if model := getenv("PEER_MODEL_GEMINI"); model != "" {
		return model
	}
	if model := getenv("GEMINI_MODEL"); model != "" {
		return model
	}
	return gemini.DefaultModel
}

func parseAgyModelSlugs(raw string) []string {
	var models []string
	for _, line := range strings.Split(raw, "\n") {
		slug, _, ok := strings.Cut(line, "\t")
		if ok && slug != "" {
			models = append(models, slug)
		}
	}
	return models
}

func agyOffersModel(models []string, requested string) bool {
	for _, model := range models {
		if model == requested {
			return true
		}
	}
	return false
}

func geminiModelFix(requested string, models []string) string {
	alternatives := preferredGeminiModels(requested, models)
	if len(alternatives) == 0 {
		return "set PEER_MODEL_GEMINI to an available gemini-* model from `agy models`"
	}
	return "set PEER_MODEL_GEMINI to one of: " + strings.Join(alternatives, ", ")
}

func preferredGeminiModels(requested string, models []string) []string {
	requestedFamily, requestedEffort := geminiModelParts(requested)
	var sameFamily, sameEffort, other []string
	seen := make(map[string]bool)
	for _, model := range models {
		family, effort := geminiModelParts(model)
		if family == "" || seen[model] {
			continue
		}
		seen[model] = true
		switch {
		case family == requestedFamily:
			sameFamily = append(sameFamily, model)
		case effort != "" && effort == requestedEffort:
			sameEffort = append(sameEffort, model)
		default:
			other = append(other, model)
		}
	}
	preferred := append(sameFamily, sameEffort...)
	preferred = append(preferred, other...)
	if len(preferred) > 4 {
		return preferred[:4]
	}
	return preferred
}

func geminiModelParts(model string) (family, effort string) {
	if !strings.HasPrefix(model, "gemini-") {
		return "", ""
	}
	parts := strings.Split(strings.TrimPrefix(model, "gemini-"), "-")
	if len(parts) > 0 && isGeminiVersion(parts[0]) {
		parts = parts[1:]
	}
	if slices.Contains(parts, "") {
		return "", ""
	}
	if len(parts) < 2 || slices.Contains(parts, "orchestrator") {
		return "", ""
	}
	return strings.Join(parts, "-"), parts[len(parts)-1]
}

func isGeminiVersion(part string) bool {
	if part == "" {
		return false
	}
	for _, r := range part {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

func hasExitCode(err error, want int) bool {
	exit, ok := err.(interface{ ExitCode() int })
	return ok && exit.ExitCode() == want
}

// two exact forms below are fully represented by Warning, Fix and Caveat. An
// unrecognised form remains in Note instead of silently dropping a new driver
// fact.
var checkAgyVersionFor = gemini.CheckAgyVersionFor

func isAgySetupDriftNote(note string, drift gemini.AgyVersionDrift) bool {
	if drift.Absent {
		return note == fmt.Sprintf("agy installed version unavailable vs measured %s: gemini's limits count as not enforced. Set PEER_AGY_BIN to an executable measured copy; peer-setup does not provision agy.", drift.Pin)
	}
	if drift.Drifted {
		return note == drift.DriftMessage()+"; gemini's limits count as not enforced. Set PEER_AGY_BIN to an executable measured copy; peer-setup does not provision agy."
	}
	return false
}

func exitOne(err error) bool { e, ok := err.(*exec.ExitError); return ok && e.ExitCode() == 1 }

func InstallCommand(platform string) string {
	switch platform {
	case "darwin":
		return "open https://antigravity.google/cli"
	case "windows":
		return "powershell -NoProfile -Command Start-Process https://antigravity.google/cli"
	default:
		return "open https://antigravity.google/cli in a browser (xdg-open is not on every headless Linux host)"
	}
}

func ShellCommand(platform, path string, args ...string) string {
	var command string
	if platform == "windows" {
		command = "& '" + strings.ReplaceAll(path, "'", "''") + "'"
	} else {
		command = "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
	}
	if len(args) > 0 {
		command += " " + strings.Join(args, " ")
	}
	return command
}

func joinPlatformNames(platforms []string, conj string) string {
	names := make([]string, len(platforms))
	for i, p := range platforms {
		names[i] = fence.PlatformName(p)
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " " + conj + " " + names[len(names)-1]
	}
}

type seatDriftSpec struct {
	product          string
	installed        string
	measured         string
	date             string
	measuredPlatform string
	absent           bool
	drifted          bool
	claimsEffect     string
}

func formatSeatDrift(spec seatDriftSpec) string {
	if spec.absent {
		return fmt.Sprintf("installed %s version unavailable vs measured %s %s; %s (measured %s on %s)",
			spec.product, spec.product, spec.measured, spec.claimsEffect, spec.date, spec.measuredPlatform)
	}
	if !spec.drifted {
		return ""
	}
	consequence := fmt.Sprintf("%s (measured %s on %s)", spec.claimsEffect, spec.date, spec.measuredPlatform)
	return version.DriftMessage(spec.product+" "+spec.installed, spec.product+" "+spec.measured, consequence)
}

func peerSetupPath() string {
	if self, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(self), "peer-setup")
	}
	return "peer-setup"
}
