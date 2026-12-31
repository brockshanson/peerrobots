package copilot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/project"
)

var _ driver.ReadLimiter = (*Driver)(nil)
var _ driver.JobReadLimiter = (*Driver)(nil)
var _ driver.ProjectReader = (*Driver)(nil)

// CanLimitReads implements driver.ReadLimiter. It needs Copilot's own sandbox.
func (d *Driver) CanLimitReads() bool {
	return d.cfg.Platform == "darwin" || d.cfg.Platform == "linux" && d.sandboxStarts() || d.cfg.Platform == "windows" && !d.cfg.WorkspaceWrite
}

// LimitReads keeps file tools and commands to the engagement's folder.
func (d *Driver) LimitReads() bool {
	d.limitReads = d.CanLimitReads()
	return d.limitReads
}

func (d *Driver) CanReadProject() bool {
	return !d.cfg.WorkspaceWrite && d.cfg.Platform != "windows" && d.CanLimitReads()
}

func (d *Driver) ReadProject() bool {
	d.projectReads = d.CanReadProject() && d.LimitReads()
	return d.projectReads
}

func (d *Driver) OpenProject() bool {
	d.opensProject = d.CanReadProject()
	return d.opensProject
}

// ReadsOnlyOwnFolder reports that a launch without the project reads less, not more.
func (d *Driver) ReadsOnlyOwnFolder() bool {
	return d.cfg.Platform == "windows" && !d.cfg.WorkspaceWrite
}

func openProject(view *project.View, own string) (opened string, closed []string, err error) {
	if view == nil {
		return "", nil, errors.New("copilot: this ask reads the project, and peer did not say which")
	}
	for _, path := range view.Hide {
		beside, err := besides(path, own)
		if err != nil {
			return "", nil, fmt.Errorf("copilot: list what to close around this ask's own folder: %w", err)
		}
		closed = append(closed, beside...)
	}
	return view.Dir, closed, nil
}

// ADR 0026: Copilot does not start below a closed folder.
func besides(path, own string) ([]string, error) {
	if path == own || !strings.HasPrefix(own, path+string(filepath.Separator)) {
		return []string{path}, nil
	}
	var out []string
	for path != own {
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		rest, _ := filepath.Rel(path, own)
		next, _, _ := strings.Cut(rest, string(filepath.Separator))
		for _, entry := range entries {
			if entry.Name() != next {
				out = append(out, filepath.Join(path, entry.Name()))
			}
		}
		path = filepath.Join(path, next)
	}
	return out, nil
}

// CanLimitJobReads implements driver.JobReadLimiter.
func (d *Driver) CanLimitJobReads() bool { return d.cfg.WorkspaceWrite && d.CanLimitReads() }

// LimitJobReads implements driver.JobReadLimiter.
func (d *Driver) LimitJobReads() bool { return d.CanLimitJobReads() && d.LimitReads() }

func askFolder(workdir *string) (string, error) {
	if workdir == nil || *workdir == "" {
		return "", errors.New("copilot: a limited ask needs a folder of its own")
	}
	return jobplaces.Resolve(*workdir)
}

func (d *Driver) windowsPackages() []string {
	base := d.getenv("LOCALAPPDATA")
	if d.cfg.Platform != "windows" || !filepath.IsAbs(base) {
		return nil
	}
	return jobplaces.Existing([]string{filepath.Join(base, "copilot", "pkg")})
}

func (d *Driver) jobTools(home *scopedHome, worktree, base string, also []string) []string {
	out := []string{home.binDir, home.toolDir, filepath.Join(home.root, "sys")}
	for _, dir := range []string{home.binDir, home.toolDir} {
		links, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, link := range links {
			if program, err := jobplaces.Resolve(link); err == nil {
				out = append(out, program)
			}
		}
	}
	out = append(out, jobplaces.Tools(d.getenv, d.cfg.Platform)...)
	out = append(out, jobplaces.ModuleFolders(jobplaces.GoModules(d.getenv), worktree, base)...)
	for _, place := range also {
		if real, err := jobplaces.Resolve(place); err == nil {
			out = append(out, real)
		}
	}
	slices.Sort(out)
	return jobplaces.Existing(slices.Compact(out))
}

func (d *Driver) getenv(name string) string {
	for _, kv := range slices.Backward(d.cfg.Environ()) {
		got, value, _ := strings.Cut(kv, "=")
		if got == name || d.cfg.Platform == "windows" && strings.EqualFold(got, name) {
			return value
		}
	}
	return ""
}

func (d *Driver) turnEnv(home *scopedHome, worktree string) (path string, env []string) {
	path = home.binDir
	// With its sandbox on, Copilot starts rg through a shell that it looks up on this path.
	if root := d.getenv("SystemRoot"); d.cfg.Platform == "windows" && d.sandboxed() && filepath.IsAbs(root) {
		path += string(os.PathListSeparator) + filepath.Join(root, "System32", "WindowsPowerShell", "v1.0")
	} else if d.shellForSearch() {
		path += string(os.PathListSeparator) + home.toolDir
	}
	env = spawnEnv(d.cfg.Environ(), home.root, path)
	if d.cfg.WorkspaceWrite {
		path, env = home.hirePath(), hireSpawnEnv(d.cfg.Environ(), home, worktree)
	}
	// Copilot's sandbox opens whatever these name.
	if d.cfg.Platform == "windows" && d.sandboxed() {
		env = slices.DeleteFunc(env, func(kv string) bool {
			name, _, _ := strings.Cut(kv, "=")
			return strings.EqualFold(name, "TEMP") || strings.EqualFold(name, "TMP")
		})
		env = append(env, "TEMP="+home.tmpDir(), "TMP="+home.tmpDir())
	} else if d.limitReads && !d.cfg.WorkspaceWrite {
		env = withEnv(env, "TMPDIR", home.tmpDir())
	}
	if d.limitReads {
		env = append(env, "GIT_CONFIG_NOSYSTEM=1")
	}
	return path, env
}

func (d *Driver) shellForSearch() bool {
	return d.cfg.Platform == "linux" && !d.cfg.WorkspaceWrite && d.sandboxed()
}

func linkShell(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Symlink("/bin/sh", filepath.Join(dir, "sh")); err != nil && !os.IsExist(err) {
		return err
	}
	return nil
}

func sharedSettings(platform string) []string {
	if platform != "darwin" {
		return nil
	}
	out := []string{"/opt/homebrew/var", "/Library/Application Support"}
	entries, _ := filepath.Glob("/opt/homebrew/etc/*")
	for _, entry := range entries {
		if name := filepath.Base(entry); name != "ca-certificates" && !strings.HasPrefix(name, "openssl@") {
			out = append(out, entry)
		}
	}
	return jobplaces.Existing(out)
}

var _ driver.LimitResetter = (*Driver)(nil)

func (d *Driver) ResetLimits() {
	d.opensProject = false
	d.limitReads, d.projectReads, d.limitSecrets, d.ownFence, d.sites, d.web, d.noSearch = false, false, false, false, nil, nil, nil
}
