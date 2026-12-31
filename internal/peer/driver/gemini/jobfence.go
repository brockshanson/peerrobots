package gemini

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

var jobHosts = []string{
	"daily-cloudcode-pa.googleapis.com", "www.googleapis.com", "oauth2.googleapis.com",
	"cloudcode-pa.googleapis.com", "cloudresourcemanager.googleapis.com",
	"businessaicode.googleapis.com", "businessaicode.us.rep.googleapis.com", "businessaicode.eu.rep.googleapis.com",
	"aiplatform.googleapis.com", "aiplatform.us.rep.googleapis.com", "aiplatform.eu.rep.googleapis.com",
	"discoveryengine.googleapis.com", "us-discoveryengine.googleapis.com", "eu-discoveryengine.googleapis.com",
	"accounts.google.com", "sts.googleapis.com", "auth.cloud.google", "antigravity.google",
}

var hostsAgyWorksWithout = []string{"aicode.googleapis.com", "play.googleapis.com", "lh3.googleusercontent.com"}

const jobCommandRule = "command(*)"

var checkJobRules = outerfence.CheckDarwinJobRules

var quickCheckJob = outerfence.QuickCheck.Job

type jobRules struct{ sites, plain bool }

func (d *Driver) rulesHold(ctx context.Context, sandboxExec string) error {
	want := jobRules{sites: len(d.sites) > 0, plain: d.plainJob}
	if d.heldRules != nil && *d.heldRules == want {
		return nil
	}
	if err := checkJobRules(ctx, sandboxExec, os.TempDir(), want.sites, want.plain); err != nil {
		return err
	}
	d.heldRules = &want
	return nil
}

func (d *Driver) buildJobSpawn(ctx context.Context, sh *scopedHome, addDir string, open opened, agyPath, logPath string, args []string) (_ outerSpawn, err error) {
	sandboxExec, err := lookPathSandboxExec()
	if err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: the job fence needs sandbox-exec: %w", err)
	}
	if !d.standIn {
		if err := d.rulesHold(ctx, sandboxExec); err != nil {
			return outerSpawn{}, fmt.Errorf("gemini: %w", err)
		}
		d.heldRules = nil
	}
	paths := outerfence.JobPaths{Plain: d.plainJob, GitDir: open.git, Readable: slices.Clone(open.modules), Hidden: slices.Concat(sh.hidden, open.closed)}
	if open.project != "" {
		paths.Readable = append(paths.Readable, open.project)
	}
	for _, tool := range slices.Concat(jobplaces.Tools(d.cfg.Getenv, "darwin"), open.also) {
		if real, err := jobplaces.Resolve(tool); err == nil {
			paths.Readable = append(paths.Readable, real)
		}
	}
	keychains := filepath.Join(sh.Root, keychainsRelDir)
	if !sh.KeychainLinked {
		keychains = sh.Root
	}
	for _, p := range []struct {
		into *string
		path string
	}{
		{&paths.Worktree, addDir},
		{&paths.Home, sh.Root},
		{&paths.Keychains, keychains},
		{&paths.Program, agyPath},
		{&paths.LogFile, logPath},
	} {
		if *p.into, err = jobplaces.Resolve(p.path); err != nil {
			return outerSpawn{}, fmt.Errorf("gemini: resolve a path for the job fence: %w", err)
		}
	}
	sh.goModules, sh.started = open.cache, true
	if d.plainJob {
		return d.jobSpawn(ctx, sh, sandboxExec, paths, open.closed, args, nil)
	}
	proxy, err := siteproxy.Start(siteproxy.Config{Hosts: jobHosts, Log: siteproxy.PrintRefusals(d.cfg.Stderr, "gemini", hostsAgyWorksWithout...)})
	if err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: %w", err)
	}
	stop := proxy.Close
	defer func() {
		if err != nil {
			_ = stop()
		}
	}()
	paths.ProxyPort = proxy.Port()
	sh.proxyURL = proxy.URL()
	if len(d.sites) > 0 {
		var sites *siteproxy.Proxy
		sites, err = siteproxy.Start(siteproxy.Config{Hosts: d.sites, Log: siteproxy.PrintRefusals(d.cfg.Stderr, "a command gemini ran")})
		if err != nil {
			return outerSpawn{}, fmt.Errorf("gemini: %w", err)
		}
		stop = func() error { return errors.Join(proxy.Close(), sites.Close()) }
		paths.SitesPort = sites.Port()
		sh.sitesURL = sites.URL()
		if err = sh.startShellsWith(sh.sitesURL, proxyVars); err != nil {
			return outerSpawn{}, fmt.Errorf("gemini: named sites: %w", err)
		}
		paths.Readable = append(paths.Readable, filepath.Join(paths.Home, filepath.Base(filepath.Dir(sh.shellStart))))
	}
	return d.jobSpawn(ctx, sh, sandboxExec, paths, open.closed, args, stop)
}

func (d *Driver) jobSpawn(ctx context.Context, sh *scopedHome, sandboxExec string, paths outerfence.JobPaths, closed, args []string, stop func() error) (outerSpawn, error) {
	profile, err := outerfence.MaterializeDarwinJobProfile(sh.Root, paths)
	if err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: %w", err)
	}
	spawn := outerSpawn{
		Path: sandboxExec, Args: append(outerfence.DarwinJobWrapperArgv(profile, paths), args...),
		wrapper: outerWrapperDarwinJob, profilePath: profile, jobPaths: paths, stop: stop,
	}
	if d.standIn {
		return spawn, nil
	}
	results := outerfence.ResultsDir(d.cfg.Getenv, d.cfg.RealHome)
	check := outerfence.QuickCheck{SandboxExec: sandboxExec, Profile: profile, Results: results, Hire: !d.cfg.Ask}
	for _, path := range closed {
		check.Extra = append(check.Extra, outerfence.HiddenStep(path)...)
	}
	if err = quickCheckJob(check, ctx, paths); err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: %w", err)
	}
	full := d.cfg.checkJob
	if full == nil {
		full = checkJob
	}
	if err = full(ctx, d, &selfcheck.Store{Dir: results, Tell: d.cfg.Stderr}, d.checkKey(sh, spawn, d.fenceArgsFor(sh.Mode, paths.Worktree, sh.AgentID)), paths.Program); err != nil {
		return outerSpawn{}, fmt.Errorf("gemini: %w", err)
	}
	return spawn, nil
}

func (d *Driver) fenceArgsFor(mode fenceMode, addDir, agentID string) []string {
	args := fenceRelevantArgs(mode, addDir, agentID)
	if d.jobFence {
		args = slices.DeleteFunc(args, func(a string) bool { return a == "--sandbox" })
	}
	return args
}

func verifyJobFence(spawn outerSpawn, env []string, sh *scopedHome) fenceVerdict {
	path, err := lookPathSandboxExec()
	want := outerfence.DarwinJobWrapperArgv(spawn.profilePath, spawn.jobPaths)
	p := spawn.jobPaths
	switch {
	case err != nil || spawn.Path != path:
		return fenceVerdict{Reason: "agy would not start through sandbox-exec", HardRefuse: true}
	case !outerfence.DarwinJobProfileMatches(spawn.profilePath, spawn.jobPaths):
		return fenceVerdict{Reason: "the job fence profile is not the one peer wrote", HardRefuse: true}
	case len(spawn.Args) < len(want) || !slices.Equal(spawn.Args[:len(want)], want):
		return fenceVerdict{Reason: "the sandbox-exec arguments do not match the job fence", HardRefuse: true}
	case p.Plain != (p.ProxyPort == 0) || p.Plain != (sh.proxyURL == ""):
		return fenceVerdict{Reason: "the job's network rules do not match its fence", HardRefuse: true}
	case !p.Plain && !slices.Contains(env, "HTTPS_PROXY="+sh.proxyURL):
		return fenceVerdict{Reason: "the job has no local proxy", HardRefuse: true}
	case (p.SitesPort == 0) != (sh.sitesURL == ""):
		return fenceVerdict{Reason: "the job's proxy for named sites does not match its fence", HardRefuse: true}
	}
	for _, dir := range []string{p.Worktree, p.Home, p.Keychains, p.Program, p.LogFile} {
		if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
			return fenceVerdict{Reason: "the job fence has an empty or root path", HardRefuse: true}
		}
	}
	return fenceVerdict{Verified: true}
}

func (s *scopedHome) jobEnv() []string {
	var env []string
	if s.started {
		name, dir := outerfence.SwiftCache(s.TmpDir)
		env = []string{"GOPROXY=off", "GIT_CONFIG_NOSYSTEM=1", name + "=" + dir}
	}
	if s.proxyURL != "" {
		env = append(env, "HTTPS_PROXY="+s.proxyURL, "HTTP_PROXY="+s.proxyURL, "NO_PROXY=127.0.0.1,localhost")
	}
	if s.shellStart != "" {
		env = append(env, "BASH_ENV="+s.shellStart, "ZDOTDIR="+filepath.Dir(s.shellStart), "npm_config_cache="+filepath.Join(s.TmpDir, "npm"))
	}
	if s.goModules != "" {
		env = append(env, "GOMODCACHE="+s.goModules)
	}
	return env
}

func (s outerSpawn) close() error {
	if s.stop == nil {
		return nil
	}
	return s.stop()
}
