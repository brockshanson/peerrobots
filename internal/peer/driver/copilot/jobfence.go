package copilot

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

const (
	sandboxExecPath = "/usr/bin/sandbox-exec"
	unpackWait      = 60 * time.Second
	noProxyPort     = 1
)

var ownDirs = []string{"session-state", "logs", "tmp", "usage"}

var (
	_ driver.SecretsLimiter = (*Driver)(nil)
	_ driver.OwnFencer      = (*Driver)(nil)
)

func (d *Driver) UseOwnFence() bool {
	d.ownFence = true
	return d.jobFence()
}

func (d *Driver) LimitSecrets() bool {
	d.limitSecrets = true
	return true
}

func (d *Driver) jobFence() bool {
	return (d.limitSecrets || d.ownFence) && d.cfg.WorkspaceWrite && d.cfg.Platform == "darwin"
}

type jobPlan struct {
	home           *scopedHome
	worktree, base string
	also, closed   []string
	pinned         driver.PinnedCopilotExecutable
	args, env      []string
	followUp       bool
}

type job struct {
	path      string
	args, env []string
	stop      func()
}

const (
	tokenVar      = "COPILOT_GITHUB_TOKEN"
	hideTokenFlag = "--secret-env-vars=" + tokenVar
)

func writeGitWithoutToken(dir, path string) error {
	for _, from := range filepath.SplitList(path) {
		if git := filepath.Join(from, "git"); executableOnPath(from, "git") {
			script := "#!/bin/sh\nunset " + tokenVar + "\nexec '" + strings.ReplaceAll(git, "'", `'\''`) + "' \"$@\"\n"
			return os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700)
		}
	}
	return nil
}

func (l *loginIdentity) moveTokenToEnv() ([]string, error) {
	var last struct{ Host, Login string }
	if err := json.Unmarshal(l.LastLoggedInUser, &last); err != nil {
		return nil, err
	}
	token := ""
	for _, raw := range l.AuthTokens {
		var next string
		if json.Unmarshal(raw, &next) != nil || next == "" || token != "" && next != token {
			return nil, errors.New("Copilot's sign-in is saved in a plain file here, in a form that peer cannot keep from its tools, so the job did not start. Run `copilot login` to save it in the macOS keychain")
		}
		token = next
	}
	l.AuthTokens = nil
	return []string{tokenVar + "=" + token, "COPILOT_GH_HOST=" + strings.TrimPrefix(last.Host, "https://")}, nil
}

type jobFence struct {
	d        *Driver
	root     string
	allowed  string
	profile  string
	settings []byte
	paths    outerfence.JobPaths
	env      []string
	tools    string
	install  string
	signIn   []string
	closers  []func()
}

func (f *jobFence) close() {
	for _, stop := range slices.Backward(f.closers) {
		stop()
	}
}

func (f *jobFence) wrap(p outerfence.JobPaths) []string {
	return outerfence.DarwinJobWrapperArgv(f.profile, p)
}

func startJob(ctx context.Context, d *Driver, plan jobPlan) (_ job, err error) {
	f := &jobFence{d: d, tools: hireToolsFlagValue}
	defer func() {
		if err != nil {
			f.close()
			err = fmt.Errorf("copilot: %w", err)
		}
	}()
	args, err := f.prepare(ctx, plan)
	if err != nil {
		return job{}, err
	}
	if err := f.quickCheck(ctx); err != nil {
		return job{}, err
	}
	key, results := f.key(plan), &selfcheck.Store{Dir: f.results(), Tell: d.cfg.Stderr}
	program := driver.CheckedProgram{Install: key.Install, Version: d.lastSeatVersion, Program: plan.pinned.Program(), Node: plan.pinned.NodePath(), FromSession: plan.followUp,
		Results: results.Dir, Getenv: outerfence.Lookup(d.cfg.Environ()), Stderr: d.cfg.Stderr}
	if err := d.Checked("copilot", program, func() error { return results.Once(ctx, key, f.report, checkedLimits...) }); err != nil {
		return job{}, err
	}
	return job{path: sandboxExecPath, args: append(f.wrap(f.paths), args...), env: f.env, stop: f.close}, nil
}

func (f *jobFence) results() string {
	return outerfence.ResultsDir(outerfence.Lookup(f.d.cfg.Environ()), f.d.cfg.RealHome)
}

func (f *jobFence) key(plan jobPlan) selfcheck.Key {
	profile, err := os.ReadFile(f.profile)
	if err != nil {
		return selfcheck.Key{}
	}
	job := selfcheck.Hire
	if plan.followUp {
		job = selfcheck.FollowUp
	}
	launch := selfcheck.Launch{
		Args: append(f.wrap(f.paths), append([]string{f.tools}, f.d.sites...)...), Env: f.env,
		Settings: map[string]string{"profile": string(profile), "settings": string(f.settings)},
		PerJob: map[string]string{f.root: "job", f.paths.Worktree: "work", f.paths.Home: "home", f.paths.Program: "program",
			fmt.Sprintf("localhost:%d", f.paths.ProxyPort): "search", fmt.Sprintf("localhost:%d", f.paths.SitesPort): "sites", fmt.Sprintf("127.0.0.1:%d", f.paths.SitesPort): "sites"},
	}
	return selfcheck.NewKey("copilot", plan.pinned.EntryPath(), f.install, job, launch, policyPaths()...)
}

func policyPaths() []string {
	managed, plist := "/Library/Managed Preferences", "com.github.copilot.plist"
	return []string{"/Library/Application Support/GitHubCopilot", filepath.Join(managed, plist), filepath.Join(managed, os.Getenv("USER"), plist)}
}

var quickCheckJob = outerfence.QuickCheck.Job

func (f *jobFence) quickCheck(ctx context.Context) error {
	return quickCheckJob(outerfence.QuickCheck{SandboxExec: sandboxExecPath, Profile: f.profile, Root: f.root, Results: f.results(), Hire: true}, ctx, f.paths)
}

func (f *jobFence) prepare(ctx context.Context, plan jobPlan) ([]string, error) {
	home := plan.home
	identity, err := readLoginIdentity(filepath.Join(home.root, "config.json"))
	if err != nil {
		return nil, err
	}
	if identity.hasStoredToken() {
		if f.signIn, err = identity.moveTokenToEnv(); err != nil {
			return nil, err
		}
		config, err := json.Marshal(identity)
		if err != nil {
			return nil, err
		}
		if err := fsutil.WriteFile(filepath.Join(home.root, "config.json"), config, 0o600); err != nil {
			return nil, err
		}
	}
	root, err := os.MkdirTemp("", "peer-copilot-")
	if err != nil {
		return nil, err
	}
	f.closers = append(f.closers, func() { _ = os.RemoveAll(root) })
	if f.root, err = jobplaces.Resolve(root); err != nil {
		return nil, err
	}
	for _, dir := range ownDirs {
		if err := os.MkdirAll(filepath.Join(home.root, dir), 0o700); err != nil {
			return nil, err
		}
	}
	program, args, err := f.nativeProgram(plan)
	if err != nil {
		return nil, err
	}
	if err := f.fence(plan, program); err != nil {
		return nil, err
	}
	if len(f.signIn) > 0 {
		args = append(slices.Clone(args), hideTokenFlag)
	}
	return args, f.unpack(ctx)
}

func (f *jobFence) nativeProgram(plan jobPlan) (string, []string, error) {
	if plan.pinned.NodeSHA256() != "" {
		return "", nil, driver.ErrNoNPMCopilot
	}
	f.install = plan.pinned.EntrySHA256()
	name, args := plan.pinned.Command(plan.args)
	return name, args, nil
}

func installedCopy(pinned driver.PinnedCopilotExecutable, platform, version string) (string, error) {
	install := pinned.EntrySHA256() + pinned.NodeSHA256()
	if pinned.NodeSHA256() == "" {
		return install, nil
	}
	install += version
	native, err := driver.NPMCopilotProgram(pinned.EntryPath(), platform)
	if errors.Is(err, driver.ErrNoNPMCopilot) {
		return install, nil
	}
	if err != nil {
		return "", err
	}
	sum, err := agyfreeze.SHA256File(native)
	return install + sum, err
}

func (f *jobFence) fence(plan jobPlan, program string) error {
	d, home := f.d, plan.home
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return fmt.Errorf("list the files to hide: %w", err)
	}
	files = files.With(plan.closed)
	f.paths = outerfence.JobPaths{
		ProxyPort: cmp.Or(home.searchPort, noProxyPort), GitDir: jobplaces.GitCommonDir(plan.worktree),
		Copilot: &outerfence.CopilotJob{ReadAnything: !d.limitReads},
	}
	for into, path := range map[*string]string{
		&f.paths.Worktree: plan.worktree, &f.paths.Home: home.root, &f.paths.Program: program,
		&f.paths.Keychains: filepath.Join(home.root, "Library", "Keychains"),
	} {
		if *into, err = jobplaces.Resolve(path); err != nil {
			return err
		}
	}
	f.paths.Hidden = append(slices.Clone(files.Paths), filepath.Dir(f.paths.Home))
	f.paths.LogFile = filepath.Join(f.paths.Home, "logs", "fence")
	f.env = slices.Clone(plan.env)
	if !d.limitReads {
		f.env = append(f.env, "GIT_CONFIG_NOSYSTEM=1")
	}
	swiftVar, swiftDir := outerfence.SwiftCache(workspaceGoTmpDir(plan.worktree))
	forCommands := map[string]string{"TMPDIR": workspaceGoTmpDir(plan.worktree), swiftVar: swiftDir}
	if len(d.sites) > 0 {
		proxy, err := siteproxy.Start(siteproxy.Config{Hosts: d.sites, Log: siteproxy.PrintRefusals(d.cfg.Stderr, "a command copilot ran")})
		if err != nil {
			return err
		}
		f.closers = append(f.closers, func() { _ = proxy.Close() })
		f.paths.SitesPort = proxy.Port()
		for _, name := range []string{"HTTPS_PROXY", "https_proxy", "npm_config_https_proxy"} {
			forCommands[name] = proxy.URL()
		}
	}
	if f.settings, err = json.Marshal(map[string]any{"env": forCommands}); err != nil {
		return err
	}
	if err := fsutil.WriteFile(filepath.Join(home.root, "settings.json"), f.settings, 0o600); err != nil {
		return err
	}
	for _, place := range append(d.jobTools(home, plan.worktree, plan.base, plan.also), home.cacheDir) {
		if real, err := jobplaces.Resolve(place); err == nil {
			f.paths.Readable = append(f.paths.Readable, real)
		}
	}
	f.allowed = filepath.Join(f.root, "allowed")
	if err := os.Mkdir(f.allowed, 0o700); err != nil {
		return err
	}
	f.paths.Readable = append(f.paths.Readable, f.allowed)
	if len(f.signIn) > 0 {
		bin := filepath.Join(f.root, "bin")
		if err := os.Mkdir(bin, 0o700); err != nil {
			return err
		}
		path := outerfence.Lookup(f.env)("PATH")
		if err := writeGitWithoutToken(bin, path); err != nil {
			return err
		}
		f.paths.Readable = append(f.paths.Readable, bin)
		f.env = append(withEnv(f.env, "PATH", bin+":"+path), f.signIn...)
	}
	f.profile, err = outerfence.MaterializeDarwinJobProfile(f.root, f.paths)
	return err
}

func (f *jobFence) unpack(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, unpackWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.paths.Program, "--version")
	cmd.Dir, cmd.Env = f.root, withEnv(f.env, "HOME", f.root, "COPILOT_HOME", f.root)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Copilot did not start: %w: %s", err, strings.TrimSpace(string(out[:min(len(out), 300)])))
	}
	return nil
}

func withEnv(env []string, pairs ...string) []string {
	out := slices.Clone(env)
	for i := 0; i < len(pairs); i += 2 {
		out = slices.DeleteFunc(out, func(kv string) bool { return strings.HasPrefix(kv, pairs[i]+"=") })
		out = append(out, pairs[i]+"="+pairs[i+1])
	}
	return out
}
