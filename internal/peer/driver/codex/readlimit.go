package codex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

var _ driver.ReadLimiter = (*Driver)(nil)
var _ driver.JobReadLimiter = (*Driver)(nil)
var _ driver.ProjectReader = (*Driver)(nil)

type jobReads struct {
	dir, base, program string
	project            *project.View
	also, closed       []string
}

func (d *Driver) CanLimitReads() bool {
	return slices.Contains([]string{"darwin", "linux", "windows"}, d.targetPlatform())
}

// LimitReads keeps commands to the ask's own folder and this machine's tools.
func (d *Driver) LimitReads() bool {
	d.limitReads = d.CanLimitReads()
	return d.limitReads
}

// CanReadProject implements driver.ProjectReader.
func (d *Driver) CanReadProject() bool { return d.CanLimitReads() }

// ReadProject also opens the project, its Git folder and the Go modules it lists.
func (d *Driver) ReadProject() bool {
	d.projectReads = d.LimitReads()
	return d.projectReads
}

// CanLimitJobReads implements driver.JobReadLimiter.
func (d *Driver) CanLimitJobReads() bool { return d.cfg.WorkspaceWrite && d.CanLimitReads() }

// LimitJobReads keeps commands to the worktree, its .git folder, this machine's
// tools and the Go modules the job started with.
func (d *Driver) LimitJobReads() bool {
	d.jobReads = d.CanLimitJobReads() && d.LimitReads()
	return d.jobReads
}

// Refusing /tmp stops codex on Linux, and not refusing it opens /tmp on macOS (docs/adr/0021).
func (d *Driver) limitedProfileArgs(write bool, job jobReads, files hidden.Files) ([]string, error) {
	places, err := d.readRules(job, files)
	if err != nil {
		return nil, err
	}
	extends, rules := "", []string{`":minimal"="read"`}
	switch {
	case d.targetPlatform() == "darwin" && write:
		extends, rules = `extends=":workspace",`, append(rules, `":root"="deny"`, `":slash_tmp"="deny"`, `"/private/var/tmp"="deny"`)
	case d.targetPlatform() == "darwin":
		extends, rules = `extends=":read-only",`, append(rules, `":root"="deny"`, `":slash_tmp"="deny"`, `"/private/var/tmp"="deny"`, `":workspace_roots"="read"`)
	case d.targetPlatform() == "windows" && write:
		extends, rules = `extends=":workspace",`, append(rules, `":root"="deny"`)
	case d.targetPlatform() == "windows":
		extends, rules = `extends=":read-only",`, append(rules, `":root"="deny"`, `":workspace_roots"="read"`)
	case write:
		rules = append(rules, `":workspace_roots"={"."="write",".git"="read",".agents"="read",".codex"="read"}`)
	default:
		rules = append(rules, `":workspace_roots"="read"`)
	}
	rules = append(rules, places...)
	closed := files.Covered().Paths
	if d.projectReads {
		closed = append(slices.Clone(closed), job.project.Hide...)
		slices.Sort(closed)
	}
	if d.HidesWithMounts() {
		closed = hidden.Outermost(closed)
	}
	for _, p := range slices.Compact(closed) {
		rules = append(rules, strconv.Quote(p)+`="deny"`)
	}
	args := d.namedProfile(extends, rules)
	if d.targetPlatform() == "darwin" {
		return append(args, closedGitArgs()...), nil
	}
	args = append(args, "-c", `shell_environment_policy.set.GIT_CONFIG_NOSYSTEM="1"`)
	if d.targetPlatform() == "windows" {
		if jobplaces.RunsOwnScripts() {
			args = append(args, "-c", "shell_environment_policy.set."+jobplaces.ScriptPolicy+`="Bypass"`)
		}
		return append(append(args, "-c", `shell_environment_policy.set.GIT_CONFIG_GLOBAL="NUL"`), lineEndingArgs(job.dir)...), nil
	}
	return append(args, "-c", `shell_environment_policy.set.GIT_CONFIG_GLOBAL="/dev/null"`), nil
}

func closedGitArgs() (args []string) {
	for _, kv := range outerfence.ClosedGitConfig() {
		name, value, _ := strings.Cut(kv, "=")
		args = append(args, "-c", fmt.Sprintf("shell_environment_policy.set.%s=%q", name, value))
	}
	return args
}

// Git for Windows sets core.autocrlf in the system file that a limited job does
// not read. Without it every file checked out with CRLF shows as changed.
func lineEndingArgs(dir string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := standin.Git(ctx, "-c", seatfile.NoHooks, "-C", dir, "config", "--get", "core.autocrlf").Output()
	value := strings.ToLower(strings.TrimSpace(string(out)))
	if !slices.Contains([]string{"true", "false", "input"}, value) {
		return nil
	}
	return []string{
		"-c", `shell_environment_policy.set.GIT_CONFIG_COUNT="1"`,
		"-c", `shell_environment_policy.set.GIT_CONFIG_KEY_0="core.autocrlf"`,
		"-c", fmt.Sprintf(`shell_environment_policy.set.GIT_CONFIG_VALUE_0=%q`, value),
	}
}

func (d *Driver) readPlaces(dir string, job jobReads, program string) (places []string, gitDir string, err error) {
	places = append(jobplaces.Tools(d.cfg.Getenv, d.targetPlatform()), filepath.Dir(program))
	switch modules := jobplaces.GoModules(d.cfg.Getenv); {
	case d.projectReads && job.project == nil:
		return nil, "", errors.New("codex: this ask reads the project, and peer did not say which")
	case d.projectReads:
		gitDir = job.project.Git
		if job.project.Dir != dir {
			places = append(places, job.project.Dir)
		}
		places = append(places, jobplaces.ProjectModules(modules, job.project.GoSums)...)
	case d.jobReads:
		gitDir = jobplaces.GitCommonDir(dir)
		places = append(places, jobplaces.ModuleFolders(modules, dir, job.base)...)
		places = append(places, job.also...)
	}
	return places, gitDir, nil
}

func (d *Driver) readRules(job jobReads, files hidden.Files) ([]string, error) {
	dir, err := jobplaces.Resolve(job.dir)
	if err != nil {
		return nil, fmt.Errorf("codex: resolve the folder reads are limited to: %w", err)
	}
	program, err := jobplaces.Resolve(job.program)
	if err != nil {
		return nil, fmt.Errorf("codex: resolve the codex program: %w", err)
	}
	places, git, err := d.readPlaces(dir, job, program)
	if err != nil {
		return nil, err
	}
	if places = append(places, filepath.Join(d.cfg.CodexHome, "tmp", "arg0")); git != "" {
		places = append(places, git)
	}
	if d.helper != nil {
		places = append(places, d.helper.Folder())
	}
	var rules []string
	closedPlaces := []string{"/usr/local/etc", "/usr/local/var"}
	if shared := d.cfg.Getenv("ProgramData"); d.targetPlatform() == "windows" && filepath.IsAbs(shared) {
		closedPlaces = append(closedPlaces, shared)
	}
	for _, closed := range jobplaces.Existing(closedPlaces) {
		rules = append(rules, strconv.Quote(closed)+`="deny"`)
	}
	seen := map[string]bool{}
	for _, place := range jobplaces.Existing(places) {
		if !seen[place] && files.Holds(place) == "" {
			rules = append(rules, strconv.Quote(place)+`="read"`)
		}
		seen[place] = true
	}
	return rules, nil
}
