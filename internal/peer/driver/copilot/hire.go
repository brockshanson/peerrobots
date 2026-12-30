package copilot

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

// NestProber and its result aliases keep the test seam local to this driver
// while sharing the one seatbelt measurement implementation.
type NestProber = outerfence.NestProber
type NestProbeResult = outerfence.NestProbeResult
type NestProbeLeg = outerfence.NestProbeLeg

// DefaultNestProber is the cached real process probe used by a bare driver.
func DefaultNestProber() NestProbeResult { return defaultNestProber() }

var defaultNestProber NestProber = outerfence.DefaultNestProber

// SetNestProber changes one driver's probe before its first invocation.
func (d *Driver) SetNestProber(prober NestProber) { d.cfg.NestProber = prober }

func (d *Driver) expectedRoster() map[string]bool {
	if d.cfg.WorkspaceWrite {
		return d.withSearch(expectedHireRosterTools)
	}
	return d.withSearch(expectedRosterTools)
}

func (d *Driver) rosterGateValue() string {
	if d.cfg.WorkspaceWrite {
		return hireRosterGateValue
	}
	return toolsFlagValue
}

func (d *Driver) hireWorktree(e *driver.Engagement) (string, error) {
	if !d.cfg.WorkspaceWrite {
		return "", nil
	}
	if e.Workdir == nil || *e.Workdir == "" {
		return "", fmt.Errorf("copilot: workspace-write invocation requires an engagement worktree")
	}
	path, err := filepath.Abs(*e.Workdir)
	if err != nil {
		return "", fmt.Errorf("copilot: resolve engagement worktree: %w", err)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("copilot: resolve engagement worktree symlinks: %w", err)
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("copilot: engagement worktree is not a directory: %s", path)
	}
	return path, nil
}

// verifyHireNest runs before HOME/profile creation; a concrete kernel refusal is fatal, but a probe that cannot run is never silently misclassified as one.
func (d *Driver) verifyHireNest() error {
	if !d.cfg.WorkspaceWrite || d.cfg.Platform != "darwin" {
		return nil
	}
	prober := d.cfg.NestProber
	if prober == nil {
		prober = DefaultNestProber
	}
	if result := prober(); outerfence.IsNestedSeatbeltRefusal(result) {
		return fmt.Errorf("copilot: refusing to spawn inside an existing macOS Seatbelt (sandbox-exec control exited %d); a nested sandbox_apply would fail", result.Single.RC)
	}
	return nil
}

// linkHireBuildTools exposes only the build executables a Go worktree needs; package-manager dirs stay off PATH since one can contain gh, re-enabling Copilot's credential fallback.
func linkHireBuildTools(dir string) error {
	required := []string{"git"}
	optional := []string{"bash", "go", "gofmt", "make", "node", "npm", "python3", "rg"}
	for _, name := range append(required, optional...) {
		path, err := exec.LookPath(name)
		if err == nil {
			found := path
			if path, err = filepath.EvalSymlinks(path); err != nil {
				return fmt.Errorf("copilot: resolve hire build tool %q: %w", name, err)
			}
			if path = driver.RealProgram(found, path); path == "" {
				err = &driver.SeatBinaryError{Seat: "copilot", Path: found, Reason: driver.SeatBinaryShim}
			}
		}
		if err != nil {
			if slices.Contains(required, name) {
				return fmt.Errorf("copilot: resolve required hire build tool %q: %w", name, err)
			}
			continue
		}
		if err := linkOrCopy(runtime.GOOS, path, filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("copilot: link hire build tool %q: %w", name, err)
		}
	}
	return nil
}

type hireSpawn struct {
	path string
	args []string
}

func (d *Driver) buildHireSpawn(home *scopedHome, worktree string, args []string) (hireSpawn, error) {
	return d.buildHireSpawnAt(home, worktree, home.copilotPath, args)
}

func (d *Driver) buildHireSpawnAt(home *scopedHome, worktree, executable string, args []string) (hireSpawn, error) {
	return d.buildHireSpawnAtWithWSLInfo(home, worktree, executable, args, wsl.Current())
}

var nestedCheck = func(bwrap string) error { return outerfence.NestedBlocked(bwrap, "Copilot") }

func (d *Driver) quickCheckHire(ctx context.Context, spawn hireSpawn, worktree string) error {
	if runtime.GOOS != "linux" || filepath.Base(spawn.path) != "bwrap" {
		return nil
	}
	if err := nestedCheck(spawn.path); err != nil {
		return err
	}
	results := outerfence.ResultsDir(d.getenv, d.cfg.RealHome)
	check := outerfence.QuickCheck{Results: results, Hire: worktree != "" && d.cfg.WorkspaceWrite}
	if err := check.Bwrap(ctx, spawn.path, spawn.args, worktree, selfcheck.Writes, selfcheck.Environment); err != nil {
		return fmt.Errorf("copilot: %w", err)
	}
	return nil
}

func (d *Driver) buildHireSpawnAtWithWSL(home *scopedHome, worktree, executable string, args []string, isWSL bool) (hireSpawn, error) {
	return d.buildHireSpawnAtWithWSLInfo(home, worktree, executable, args, wsl.Info{Detected: isWSL, InteropPresent: isWSL})
}

func (d *Driver) buildHireSpawnAtWithWSLInfo(home *scopedHome, worktree, executable string, args []string, wslInfo wsl.Info) (hireSpawn, error) {
	switch d.cfg.Platform {
	case "darwin":
		return hireSpawn{path: executable, args: args}, nil
	case "linux":
		bwrap, err := outerfence.NestingBwrap()
		if outerfence.BwrapRefused(err) {
			return hireSpawn{}, err
		}
		if err != nil {
			return hireSpawn{}, fmt.Errorf("copilot: resolve bwrap for outer Linux fence: %w", err)
		}
		if worktree == "" {
			wrapper := outerfence.LinuxWriteFenceArgvWithWSLGuard([]string{home.root}, nil, nil, executable, outerfence.WSLInteropGuardFor(wslInfo))
			return hireSpawn{path: bwrap, args: append(wrapper, args...)}, nil
		}
		writable := []string{worktree, home.root}
		masks := outerfence.ExistingSockets(append([]string{"/var/run/docker.sock"}, outerfence.SessionBusCandidates()...))
		guard := outerfence.WSLInteropGuardFor(wslInfo)
		wrapper := outerfence.LinuxWriteFenceArgvWithWSLGuard(writable, outerfence.LaneGitFile(worktree), masks, executable, guard)
		admin, err := copyWorktreeAdmin(home, worktree)
		if err != nil {
			return hireSpawn{}, err
		}
		if len(d.sites) > 0 || d.web != nil {
			admin = append(admin, "--dev-bind-try", tunnelDevice, tunnelDevice)
		}
		if admin != nil {
			end := len(wrapper) - 2
			wrapper = append(append(append([]string{}, wrapper[:end]...), admin...), wrapper[end:]...)
		}
		return hireSpawn{path: bwrap, args: append(wrapper, args...)}, nil
	case "windows":
		if !d.cfg.WorkspaceWrite {
			return hireSpawn{path: executable, args: args}, nil
		}
		fallthrough
	default:
		return hireSpawn{}, fmt.Errorf("copilot: sandboxed workspace-write posture is unavailable on %s", d.cfg.Platform)
	}
}

// copyWorktreeAdmin binds a throwaway copy: Copilot's sandbox refuses every shell command unless this directory is writable, and the real one stays read-only (Fencebreak FB-GIT-01).
func copyWorktreeAdmin(home *scopedHome, worktree string) ([]string, error) {
	admin := seatfile.AdminDir(worktree)
	if admin == "" {
		return nil, nil
	}
	dst := filepath.Join(home.root, "worktree-admin")
	if err := os.RemoveAll(dst); err != nil {
		return nil, fmt.Errorf("copilot: clear the git admin copy: %w", err)
	}
	if err := os.CopyFS(dst, os.DirFS(admin)); err != nil {
		return nil, fmt.Errorf("copilot: copy the worktree's git admin directory: %w", err)
	}
	return []string{"--bind", dst, admin}, nil
}

func envValue(base []string) func(string) string {
	return func(want string) string {
		for _, kv := range base {
			name, value, ok := strings.Cut(kv, "=")
			if ok && name == want {
				return value
			}
		}
		return ""
	}
}

const copilotFenceAdvisoryText = `FENCE ADVISORY — Copilot sandboxed hire

This hire runs Copilot with its own --sandbox and a driver-authored policy.
On macOS, Copilot's MXC Seatbelt is the sole write and shell-network boundary;
on Linux, it runs inside peer's read-only-root bwrap. The policy permits work
in this engagement's worktree while refusing out-of-scope shell writes and
file edits.

Your shell runs only these programs directly: git, go, gofmt, make, npm, node,
python3, bash, sh, rg, mkdir, rm, mv, cp, touch, chmod and printf, plus curl and
wget when your role names sites. Another one, such as env, is refused by this
list, not by a ban on all commands, and the whole line is refused with it; run
it as bash -c "env".

A refusal is the fence working. Report it and continue with the worktree; do
not route around it. Your shell policy also denies git push and gh. The shared
beads ledger is outside this fence: record ledger changes through the brokered
intent file named in your brief.

The Go build cache is inside your worktree at .peer-tmp/go-build. Go temporary
files are inside your worktree at .peer-tmp/go-tmp. The first Go test can be
slow because the build cache starts cold. The temporary root is Git-excluded;
do not edit the index to hide it.

`
