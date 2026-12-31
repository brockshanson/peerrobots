package codex

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

const (
	execServerVar     = "CODEX_EXEC_SERVER_URL"
	environmentsFile  = "environments.toml"
	sandboxExecPath   = "/usr/bin/sandbox-exec"
	codexHelperName   = driver.CodexHelper
	serverStartWait   = 20 * time.Second
	serverStopWait    = 3 * time.Second
	splitInstructions = "Your commands and file edits run inside a sandbox that peer sets up. They have no network, " +
		"cannot read your other programs, and can write only where the brief says. A refused read, write or connection is that sandbox; report it."
)

const stopWithPeer = `"$@" 3>&- & p=$!
echo "$p" >&3
exec >&- 3>&-
read -r _
kill "$p"
for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$p" 2>/dev/null || exit 0; sleep 0.1; done
kill -9 "$p"`

var (
	_ driver.SecretsLimiter = (*Driver)(nil)
	_ driver.OwnFencer      = (*Driver)(nil)
)

func (d *Driver) UseOwnFence() bool {
	d.ownFence = d.targetPlatform() == "darwin"
	return d.ownFence
}

func (d *Driver) LimitSecrets() bool {
	d.limitSecrets = true
	return true
}

func (d *Driver) split() bool {
	return (d.limitSecrets || d.web || d.ownFence) && d.targetPlatform() == "darwin"
}

func (d *Driver) splitVariables(tmp, sitesURL string) (out []string) {
	if d.cfg.WorkspaceWrite {
		name, cache := outerfence.SwiftCache(tmp)
		out = append(out, name+"="+cache)
	}
	if len(d.sites) > 0 {
		out = append(out, "HTTPS_PROXY="+sitesURL, "HTTP_PROXY="+sitesURL)
	}
	return out
}

func (d *Driver) serverEnv(env []string, home, dir, sitesURL string) []string {
	env = scopedEnv(env, "CODEX_HOME", home)
	for _, kv := range d.splitVariables(filepath.Join(dir, workspaceTmpDirName), sitesURL) {
		name, value, _ := strings.Cut(kv, "=")
		env = scopedEnv(env, name, value)
	}
	return env
}

func (d *Driver) splitArgs(dir string) ([]string, error) {
	if dir == "" {
		dir = "."
	}
	real, err := jobplaces.Resolve(dir)
	if err != nil {
		return nil, fmt.Errorf("codex: find the job's folder: %w", err)
	}
	args := []string{"-c", "include_permissions_instructions=false", "-c", fmt.Sprintf("developer_instructions=%q", splitInstructions),
		"-c", `approval_policy="never"`, "-c", fmt.Sprintf(`projects={%q={trust_level="untrusted"}}`, real)}
	if d.limitReads {
		args = append(args, closedGitArgs()...)
	}
	return args, nil
}

const splitHow = "peer runs codex in two parts: the part that runs commands and edits files sits inside peer's own macOS sandbox " +
	"without the sign-in, and the part that talks to OpenAI starts no other program. Before each job peer checks this " +
	"with the installed codex, against a stand-in for the model"

func (d *Driver) claimSplit(ceiling fence.Ceiling) {
	secrets := codexSecretsSlat(d.envRehearsal(), d.cfg.WorkspaceWrite)
	if secrets.Enforcement == fence.Enforced {
		secrets.Summary = "Enforced: the agent gets only an allowlist of environment variables, and its commands cannot read your other programs' variables or command lines."
	}
	ceiling[fence.SlatSecrets] = secrets
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices, fence.SlatSecrets} {
		p := ceiling[slat]
		if p.Enforcement != fence.Enforced {
			continue
		}
		if slat == fence.SlatSecrets {
			p.How += "; " + splitHow
		} else {
			p.How = splitHow
		}
		p.Detail = fence.Detail("docs/adr/0024-codex-command-fence.md. MEASURED 2026-12-24, macOS 27.3, codex-cli 0.175.0, against a scripted local model: " +
			"TestSplitKeepsTheSignInFromCommands, TestSplitAskWritesNothingAndMayReadElsewhere, TestSplitCommandsReachOnlyNamedSites")
		ceiling[slat] = p
	}
}

type launch struct {
	path      string
	args, env []string
	stop      func()
}

type launchPlan struct {
	program   string
	source    string
	sha       string
	followUp  bool
	args, env []string
	off       []string
	job       jobReads
	write     bool
	model     string
	models    []byte
	offered   []string
	refuse    func(model string)
}

var errNoScript = errors.New("Codex's JavaScript tool did not run, so peer could not test it")

func (p launchPlan) advise(r selfcheck.Report) selfcheck.Report {
	if errors.Is(r.Stopped, errUnknownTool) {
		r.Fix = "Choose another model with --model, update peer, or use another agent"
		if len(p.offered) > 0 {
			r.Settled, r.Fix = true, fmt.Sprintf("Codex's own list has no model %q, and Codex gives an unlisted model other tools. Choose one it lists with --model: %s", p.model, strings.Join(p.offered, ", "))
		} else if p.refuse != nil {
			p.refuse(p.model)
		}
	}
	if errors.Is(r.Stopped, errNoScript) {
		gone := func(path string) bool {
			_, err := os.Stat(filepath.Join(filepath.Dir(p.program), path))
			return errors.Is(err, fs.ErrNotExist)
		}
		if gone("../codex-package.json") && gone(codexHelperName+filepath.Ext(p.program)) {
			r.Settled, r.Fix = true, "This Codex is a single file, and Codex can't work without its helper program. Put "+codexHelperName+" from the same Codex release beside "+p.source+", or delete that file and run `npm install -g @openai/codex`"
		}
	}
	return r
}

func (d *Driver) prepareLaunch(ctx context.Context, plan launchPlan) (launch, error) {
	if d.split() || d.checksJobs() {
		if why := widenedBy(d.settings, d.web, len(d.sites) > 0); why != "" {
			return launch{}, fmt.Errorf("codex: peer did not start this job because %s. %s", why, d.policyFix())
		}
		var servers []string
		servers, d.toolServers = toolServersOff(ctx, plan.program, plan.env, d.settings)
		if d.toolServers != "" {
			fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", d.toolServers)
		}
		plan.off = append(toolsOff(ctx, plan.program, plan.env), servers...)
		plan.args = append(slices.Clone(plan.off), plan.args...)
		d.addModelList(ctx, &plan)
	}
	if d.split() {
		run, err := d.startSplit(ctx, d, plan)
		if err != nil && policyRefused(err.Error()) {
			d.policyStopped = true
			return run, d.statedLimitError()
		}
		if err != nil && !errors.Is(err, errNoSignInFile) && d.onlyDefaultFence() {
			err = fmt.Errorf("%w%s", err, driver.OwnFenceOff)
		}
		return run, err
	}
	if d.checksJobs() {
		if err := plan.useModelList(d.resultsDir(plan)); err != nil {
			return launch{}, fmt.Errorf("codex: %w", err)
		}
		if err := d.checkJob(ctx, d, plan); err != nil {
			return launch{}, fmt.Errorf("codex: %w", err)
		}
	}
	env, stop, err := d.startSiteProxy(plan.env)
	return launch{path: plan.program, args: plan.args, env: env, stop: stop}, err
}

type splitRun struct {
	d       *Driver
	root    string
	home    string
	dir     string
	planted string
	profile string
	allowed string
	server  string
	port    int
	wrap    []string
	main    outerfence.CodexMain
	paths   outerfence.JobPaths
	env     []string
	off     []string
	model   string
	closers []func()
}

func (s *splitRun) close() {
	for i := len(s.closers) - 1; i >= 0; i-- {
		s.closers[i]()
	}
}

var errNoSignInFile = errors.New("peer cannot use a sign-in that Codex keeps in the macOS keychain. Set `cli_auth_credentials_store = \"file\"` in Codex's config.toml and run `codex login`, which saves it in a file instead. The file is missing")

func startSplit(ctx context.Context, d *Driver, plan launchPlan) (_ launch, err error) {
	s := &splitRun{d: d, model: plan.model}
	defer func() {
		if err != nil {
			s.close()
			err = fmt.Errorf("codex: %w", err)
		}
	}()
	if err := s.start(plan); err != nil {
		return launch{}, err
	}
	if err := plan.useModelList(filepath.Join(s.root, "codex")); err != nil {
		return launch{}, err
	}
	s.off = plan.off
	if err := s.quickCheck(ctx, plan); err != nil {
		return launch{}, err
	}
	key, results := s.key(plan), s.saved(plan)
	program := driver.CheckedProgram{Install: key.Install, Version: d.lastSeatVersion, Program: plan.program, Results: results.Dir, Getenv: d.cfg.Getenv, Stderr: d.cfg.Stderr}
	if err := d.Checked("codex", program, func() error {
		return results.Once(ctx, key, func(ctx context.Context) selfcheck.Report {
			return s.ifUnchanged(key, plan, plan.advise(s.report(ctx)))
		}, checkedLimits...)
	}); err != nil {
		return launch{}, err
	}
	return launch{path: sandboxExecPath, args: append(append([]string{}, s.wrap...), plan.args...), env: s.env, stop: s.close}, nil
}

var quickCheckJob = outerfence.QuickCheck.Job

func (s *splitRun) quickCheck(ctx context.Context, plan launchPlan) error {
	results := s.d.resultsDir(plan)
	q := outerfence.QuickCheck{SandboxExec: sandboxExecPath, Profile: s.profile, Root: s.root, Results: results, Hire: plan.write,
		Extra: outerfence.HiddenStep(s.planted)}
	if s.d.projectReads {
		for _, path := range plan.job.project.Hide {
			q.Extra = append(q.Extra, outerfence.HiddenStep(path)...)
		}
	}
	if err := quickCheckJob(q, ctx, s.paths); err != nil {
		return err
	}
	q.Profile = s.wrap[1]
	return q.CodexMain(ctx, s.main)
}

func (s *splitRun) start(plan launchPlan) error {
	root, err := os.MkdirTemp("", "peer-codex-")
	if err != nil {
		return err
	}
	s.closers = append(s.closers, func() { _ = os.RemoveAll(root) })
	if s.root, err = jobplaces.Resolve(root); err != nil {
		return err
	}
	serverHome, mainTmp := filepath.Join(s.root, "commands"), filepath.Join(s.root, "codex")
	for _, dir := range []string{serverHome, mainTmp} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	}
	if s.planted, err = plant(filepath.Join(mainTmp, "planted")); err != nil {
		return err
	}
	s.allowed = filepath.Join(serverHome, "allowed")

	dir := plan.job.dir
	if dir == "" {
		dir = "."
	}
	if dir, err = jobplaces.Resolve(dir); err != nil {
		return err
	}
	s.dir = dir
	program, err := jobplaces.Resolve(plan.program)
	if err != nil {
		return err
	}
	realHome, err := jobplaces.Resolve(s.d.cfg.CodexHome)
	if err != nil {
		return err
	}
	signIn, err := jobplaces.Resolve(filepath.Join(realHome, "auth.json"))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s", errNoSignInFile, filepath.Join(realHome, "auth.json"))
	}
	if err != nil {
		return err
	}
	if s.home, err = s.codexHome(realHome); err != nil {
		return err
	}
	paths, sitesURL, err := s.commandFence(plan, dir, program, realHome, signIn, serverHome)
	if err != nil {
		return err
	}
	relay, err := s.serve(paths, s.d.serverEnv(plan.env, serverHome, dir, sitesURL), dir)
	if err != nil {
		return err
	}

	userHome, err := jobplaces.Resolve(homeFromEnv(plan.env))
	if err != nil {
		return err
	}
	s.paths = paths
	s.main = outerfence.CodexMain{
		Program: program, Helper: filepath.Join(filepath.Dir(program), codexHelperName),
		Worktree: dir, UserHome: userHome, CodexHome: realHome, SignIn: signIn,
		Linked: linkedFiles(realHome),
	}
	s.wrap, err = s.main.Wrap(s.root)
	s.env = append(scopedEnv(scopedEnv(plan.env, "CODEX_HOME", s.home), "TMPDIR", mainTmp), execServerVar+"="+relay)
	return err
}

var userFiles = []string{"AGENTS.md", "AGENTS.override.md", "hooks.json"}

func linkedFiles(home string) (files []string) {
	for _, name := range userFiles {
		real, err := filepath.EvalSymlinks(filepath.Join(home, name))
		if err == nil && !strings.HasPrefix(real, home+string(filepath.Separator)) {
			files = append(files, real)
		}
	}
	return files
}

func (s *splitRun) codexHome(home string) (string, error) {
	if _, err := os.Lstat(filepath.Join(home, environmentsFile)); errors.Is(err, os.ErrNotExist) {
		return home, nil
	}
	if err := os.MkdirAll(filepath.Join(home, "sessions"), 0o700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return "", err
	}
	linked := filepath.Join(s.root, "home")
	if err := os.Mkdir(linked, 0o700); err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.Name() == environmentsFile {
			continue
		}
		if err := os.Symlink(filepath.Join(home, e.Name()), filepath.Join(linked, e.Name())); err != nil {
			return "", err
		}
	}
	return linked, nil
}

func (s *splitRun) commandFence(plan launchPlan, dir, program, codexHome, signIn, serverHome string) (outerfence.JobPaths, string, error) {
	d := s.d
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return outerfence.JobPaths{}, "", fmt.Errorf("list the files to hide: %w", err)
	}
	files = files.With(plan.job.closed)
	paths := outerfence.JobPaths{
		Worktree: dir, Home: serverHome, Keychains: serverHome, Program: program,
		LogFile: filepath.Join(serverHome, "log"), ProxyPort: 1,
		Hidden:   append(append([]string{}, files.Paths...), codexHome, signIn, filepath.Dir(s.planted)),
		Commands: &outerfence.CommandServer{ReadOnly: !plan.write, ReadAnything: !d.limitReads},
	}
	if d.limitReads {
		places, git, err := d.readPlaces(dir, plan.job, program)
		if err != nil {
			return outerfence.JobPaths{}, "", err
		}
		if d.projectReads {
			paths.Hidden = append(paths.Hidden, plan.job.project.Hide...)
		}
		paths.GitDir = git
		for _, place := range jobplaces.Existing(places) {
			if real, err := jobplaces.Resolve(place); err == nil {
				paths.Readable = append(paths.Readable, real)
			}
		}
	}
	if len(d.sites) == 0 {
		return paths, "", nil
	}
	proxy, err := siteproxy.Start(siteproxy.Config{Hosts: d.sites, Log: siteproxy.PrintRefusals(d.cfg.Stderr, "a command codex ran")})
	if err != nil {
		return paths, "", err
	}
	s.closers = append(s.closers, func() { _ = proxy.Close() })
	paths.SitesPort = proxy.Port()
	return paths, proxy.URL(), nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *splitRun) serve(paths outerfence.JobPaths, env []string, dir string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	profile, err := outerfence.MaterializeDarwinJobProfile(s.root, paths)
	if err != nil {
		return "", err
	}
	s.profile = profile
	digest := sha256.Sum256([]byte(token))
	args := append(outerfence.DarwinJobWrapperArgv(profile, paths), "exec-server", "--listen", "ws://127.0.0.1:0",
		"--ws-auth", "capability-token", "--ws-token-sha256", hex.EncodeToString(digest[:]))
	cmd := exec.Command("/bin/sh", append([]string{"-c", stopWithPeer, "sh", sandboxExecPath}, args...)...)
	cmd.Dir, cmd.Env = dir, env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	var stderr bytes.Buffer
	cmd.Stderr, cmd.WaitDelay = &stderr, serverStopWait
	pidOut, pidIn, err := os.Pipe()
	if err != nil {
		return "", err
	}
	cmd.ExtraFiles = []*os.File{pidIn}
	err = cmd.Start()
	_ = pidIn.Close()
	if err != nil {
		_ = pidOut.Close()
		return "", fmt.Errorf("start the process that runs commands: %w", err)
	}
	pid, scanErr := 0, error(nil)
	line := make(chan string, 1)
	exited := make(chan struct{})
	go func() {
		r := bufio.NewReader(stdout)
		first, _ := r.ReadString('\n')
		_, scanErr = fmt.Fscan(pidOut, &pid)
		_ = pidOut.Close()
		line <- strings.TrimSpace(first)
		_, _ = io.Copy(io.Discard, r)
		_ = cmd.Wait()
		close(exited)
	}()
	s.closers = append(s.closers, func() {
		_ = stdin.Close()
		select {
		case <-exited:
		case <-time.After(serverStopWait):
			_ = cmd.Process.Kill()
			_ = stdout.Close()
			<-exited
		}
	})
	select {
	case first := <-line:
		target, err := url.Parse(first)
		if err != nil || scanErr != nil || target.Scheme != "ws" || !strings.HasPrefix(target.Host, "127.0.0.1:") {
			_ = stdin.Close()
			<-exited
			return "", fmt.Errorf("the process that runs commands did not start: %s", truncate(strings.TrimSpace(stderr.String()), 300))
		}
		s.server = target.Host
		return s.relay(target.Host, token, pid)
	case <-time.After(serverStartWait):
		return "", errors.New("the process that runs commands did not start in time")
	}
}

func (s *splitRun) relay(server, token string, pid int) (string, error) {
	secret, err := newToken()
	if err != nil {
		return "", err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			conn, err := new(net.Dialer).DialContext(ctx, network, server)
			if err == nil && !running(pid) {
				_ = conn.Close()
				err = errors.New("the process that runs commands has ended")
			}
			return conn, err
		}},
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL = &url.URL{Scheme: "http", Host: server, Path: "/"}
			r.Out.Host = server
			r.Out.Header.Set("Authorization", "Bearer "+token)
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	}
	srv := &http.Server{ReadHeaderTimeout: serverStartWait, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.URL.Path), []byte("/"+secret)) != 1 {
			http.NotFound(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(l) }()
	s.closers = append(s.closers, func() { _ = srv.Close() })
	s.port = l.Addr().(*net.TCPAddr).Port
	return "ws://" + l.Addr().String() + "/" + secret, nil
}

func running(pid int) bool {
	process, err := os.FindProcess(pid)
	return err == nil && process.Signal(syscall.Signal(0)) == nil
}
