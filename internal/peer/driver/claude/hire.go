package claude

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
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

const (
	hireToolsFlagValue = "Bash,Read,Edit,Write,Glob,Grep"
	jobTmpName         = ".peer-tmp"
)

func NewHire(cfg Config) *Driver {
	cfg.WorkspaceWrite = true
	return New(cfg)
}

var _ driver.JobReadLimiter = (*Driver)(nil)
var _ driver.SecretsLimiter = (*Driver)(nil)
var _ driver.SiteOpener = (*Driver)(nil)
var _ driver.FenceAdvisor = (*Driver)(nil)
var _ hidden.Coverer = (*Driver)(nil)

func (d *Driver) canHire() bool {
	return d.cfg.WorkspaceWrite && (d.platform == "linux" || d.platform == "darwin")
}

var errNeedsToken = errors.New("a Claude hire needs a sign-in token. Run `claude setup-token` and set " + setupTokenName + " to the token it prints. Asks work without it")

func HireNeeds(getenv func(string) string) error {
	if !UsesSetupToken([]string{setupTokenName + "=" + getenv(setupTokenName)}) {
		return errNeedsToken
	}
	return nil
}

func (d *Driver) CanLimitJobReads() bool { return d.canHire() }

func (d *Driver) LimitJobReads() bool {
	d.jobReads = d.CanLimitJobReads()
	return d.jobReads
}

func (d *Driver) LimitSecrets() bool { return d.canHire() }

func (d *Driver) OpenSites([]string) error {
	if !d.cfg.WorkspaceWrite {
		return errors.New("it runs no commands, so nothing would use them")
	}
	return errors.New("peer has not tested that Claude's sandbox holds commands to a list of sites")
}

func (d *Driver) HidesWithMounts() bool { return d.canHire() && d.platform == "linux" }

type job struct {
	worktree   string
	home       string
	config     string
	configFile string
	hide       []string
	limitReads bool
	tools      []string
	links      []string
	sockets    string
}

func (d *Driver) jobFor(e *driver.Engagement, env []string) (*job, error) {
	if e.Workdir == nil || *e.Workdir == "" {
		return nil, errors.New("claude: a hire needs a worktree")
	}
	worktree, err := jobplaces.Resolve(*e.Workdir)
	if err != nil {
		return nil, fmt.Errorf("claude: find the hire's worktree: %w", err)
	}
	get := outerfence.Lookup(env)
	if get("HOME") == "" {
		return nil, errors.New("claude: HOME is not set, so peer can't find Claude's sign-in to close it")
	}
	home, err := jobplaces.Resolve(get("HOME"))
	if err != nil {
		return nil, fmt.Errorf("claude: find your home folder: %w", err)
	}
	j := &job{worktree: worktree, home: home, limitReads: d.jobReads, config: get("CLAUDE_CONFIG_DIR")}
	if j.configFile = filepath.Join(j.config, ".claude.json"); j.config == "" {
		j.config, j.configFile = filepath.Join(home, ".claude"), filepath.Join(home, ".claude.json")
	}
	if real, err := jobplaces.Resolve(j.configFile); err == nil {
		j.configFile = real
	}
	if err := os.MkdirAll(j.config, 0o700); err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	if j.config, err = jobplaces.Resolve(j.config); err != nil {
		return nil, fmt.Errorf("claude: find Claude's own folder: %w", err)
	}
	if within(j.config, worktree) || within(worktree, j.config) {
		return nil, fmt.Errorf("claude: the job's folder and Claude's own folder, %s, are inside each other, so peer can't close one and open the other", j.config)
	}
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return nil, fmt.Errorf("claude: list the files to hide: %w", err)
	}
	j.hide = files.With(e.CloseAlso).Paths
	if j.limitReads {
		j.tools = append(jobplaces.Tools(d.cfg.Getenv, d.platform), jobplaces.ModuleFolders(jobplaces.GoModules(d.cfg.Getenv), worktree, e.BaseCommit)...)
		if repo := jobplaces.GitCommonDir(worktree); repo != "" {
			j.tools = append(j.tools, repo)
		}
		j.tools = append(j.tools, policyPaths(d.platform)...)
		for _, place := range e.ReadAlso {
			if real, err := jobplaces.Resolve(place); err == nil && !within(j.config, real) && !strings.HasPrefix(real, j.configFile) {
				j.tools = append(j.tools, real)
				if real != place {
					j.links = append(j.links, place)
				}
			}
		}
	}
	return j, nil
}

func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// companyFiles start the names of an organization's settings. A job works without the rest (measured).
var companyFiles = []string{"remote-settings.json", "policy-limits.json"}

// listedFolders are there on macOS even when closed, and Claude 2.1.358 refuses every edit if it can't list one (measured).
var listedFolders = []string{"dev-mods"}

// projectFolder is the name that Claude gives the folder of a project's conversations.
func projectFolder(dir string) string {
	units := utf16.Encode([]rune(dir))
	name, hash := make([]byte, len(units)), int32(0)
	for i, u := range units {
		if hash = hash*31 + int32(u); u < 128 && (u >= '0' && u <= '9' || u >= 'A' && u <= 'Z' || u >= 'a' && u <= 'z') {
			name[i] = byte(u)
		} else {
			name[i] = '-'
		}
	}
	if len(name) <= 200 {
		return string(name)
	}
	return string(name[:200]) + "-" + strconv.FormatInt(max(int64(hash), -int64(hash)), 36)
}

func (j *job) conversations() (at, real string, err error) {
	at = filepath.Join(j.config, "projects", projectFolder(j.worktree))
	if err := os.MkdirAll(at, 0o700); err != nil {
		return "", "", fmt.Errorf("claude: %w", err)
	}
	if real, err = jobplaces.Resolve(at); err != nil {
		return "", "", fmt.Errorf("claude: find the job's conversations: %w", err)
	}
	return at, real, nil
}

// Covers over single files would not last: replacing a file takes the mount off it.
func (j *job) configMounts(program, empty string) ([]string, error) {
	at, real, err := j.conversations()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(j.config)
	if err != nil {
		return nil, fmt.Errorf("claude: list Claude's own folder: %w", err)
	}
	var args, sealed []string
	if around := j.hiddenAround(); around != "" {
		args, sealed = outerfence.EmptyFolder(around), outerfence.Sealed(around)
		if within(around, program) {
			args = append(args, outerfence.ReadOnly(program, program)...)
		}
	}
	args = append(args, outerfence.EmptyFolder(j.config)...)
	for _, entry := range entries {
		path := filepath.Join(j.config, entry.Name())
		if !slices.ContainsFunc(companyFiles, func(name string) bool { return strings.HasPrefix(entry.Name(), name) }) || slices.Contains(j.hide, path) {
			continue
		}
		if file, err := jobplaces.Resolve(path); err == nil && !slices.Contains(j.hide, file) {
			args = append(args, outerfence.ReadOnly(file, path)...)
		}
	}
	args = append(args, outerfence.Writable(real, at)...)
	if within(j.config, j.configFile) {
		args = append(args, outerfence.ReadOnly(empty, j.configFile)...)
	}
	return slices.Concat(args, outerfence.Sealed(j.config), sealed), nil
}

func (j *job) hiddenAround() string {
	for _, p := range hidden.Outermost(j.hide) {
		if p != j.config && within(p, j.config) && !within(p, j.worktree) {
			return p
		}
	}
	return ""
}

func (j *job) copies() []string {
	entries, _ := os.ReadDir(filepath.Dir(j.configFile))
	var out []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), filepath.Base(j.configFile)) && entry.Type().IsRegular() {
			out = append(out, filepath.Join(filepath.Dir(j.configFile), entry.Name()))
		}
	}
	return out
}

func (j *job) sees(path string) bool {
	return !j.limitReads || slices.ContainsFunc(append([]string{j.worktree}, j.tools...), func(open string) bool { return within(open, path) })
}

func (j *job) linkMounts() []string {
	var args, made []string
	for _, link := range slices.Sorted(slices.Values(j.links)) {
		if j.sees(link) || outerfence.InLinuxSystem(link) || slices.ContainsFunc(made, func(m string) bool { return within(m, link) }) {
			continue
		}
		if real, err := jobplaces.Resolve(link); err == nil {
			made, args = append(made, link), append(args, outerfence.LinkAt(real, link)...)
		}
	}
	return args
}

func (j *job) wrap(program, empty string) ([]string, error) {
	own, err := j.configMounts(program, empty)
	if err != nil {
		return nil, err
	}
	writable := []string{j.worktree}
	if j.sockets != "" {
		writable = append(writable, j.sockets)
	}
	pinned := outerfence.LaneGitFile(j.worktree)
	var closed []string
	for _, p := range hidden.Outermost(j.hide) {
		if !within(j.config, p) && !within(p, j.config) && !within(p, j.worktree) {
			closed = append(closed, p)
		}
	}
	var args []string
	if j.limitReads {
		args = outerfence.LinuxViewArgv(outerfence.LinuxView{ReadOnly: jobplaces.Existing(slices.Clone(j.tools)), Writable: writable, Pinned: pinned, Hidden: closed}, program)
		own = append(own, j.linkMounts()...)
	} else {
		sockets := outerfence.ExistingSockets(append([]string{"/var/run/docker.sock"}, outerfence.SessionBusCandidates()...))
		args = outerfence.LinuxWriteFenceArgvWithWSLGuard(writable, pinned, sockets, program, outerfence.WSLInteropGuardFor(wsl.Current()))
		own = append(outerfence.MaskMounts(jobplaces.Existing(closed)), own...)
	}
	for _, p := range j.copies() {
		if around := j.hiddenAround(); !within(j.config, p) && j.sees(p) && (around == "" || !within(around, p)) {
			own = append(own, outerfence.ReadOnly(empty, p)...)
		}
	}
	return outerfence.BeforeProgram(args, own), nil
}

func (d *Driver) emptySettings() (string, error) {
	results := outerfence.ResultsDir(d.cfg.Getenv, "")
	if results == "" {
		return "", errors.New("claude: peer has no folder to keep its own files in")
	}
	path := filepath.Join(filepath.Dir(results), "claude-empty.json")
	if raw, err := os.ReadFile(path); err == nil && string(raw) == "{}\n" {
		return path, nil
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("{}\n"), 0o600)); err != nil {
		return "", fmt.Errorf("claude: %w", err)
	}
	return path, nil
}

const sandboxExec = "/usr/bin/sandbox-exec"

const noProxyPort = 1

func (j *job) seatbelt(program string, port int) (outerfence.JobPaths, error) {
	program, err := jobplaces.Resolve(program)
	if err != nil {
		return outerfence.JobPaths{}, fmt.Errorf("claude: find Claude's program: %w", err)
	}
	_, conversations, err := j.conversations()
	if err != nil {
		return outerfence.JobPaths{}, err
	}
	keychains := filepath.Join(j.home, "Library", "Keychains")
	return outerfence.JobPaths{
		Worktree: j.worktree, Home: j.config, Keychains: keychains, Program: program, LogFile: filepath.Join(conversations, "fence"),
		GitDir: jobplaces.GitCommonDir(j.worktree), Hidden: j.hide, Readable: jobplaces.Existing(slices.Clone(j.tools)), ProxyPort: port,
		Claude: &outerfence.ClaudeJob{ConfigFile: j.configFile, Open: companyFiles, Listed: listedFolders, Own: conversations, ReadAnything: !j.limitReads},
	}, nil
}

func (d *Driver) around(j *job, program, sockets string, port int) (s hireSpawn, err error) {
	s.stop, j.sockets = func() {}, sockets
	if d.platform == "darwin" {
		if s.seatbelt, err = j.seatbelt(program, port); err != nil {
			return s, err
		}
		root, err := os.MkdirTemp("", "peer-claude-")
		if err != nil {
			return s, fmt.Errorf("claude: %w", err)
		}
		s.path, s.stop = sandboxExec, func() { _ = os.RemoveAll(root) }
		if s.root, err = jobplaces.Resolve(root); err == nil {
			s.profile, err = outerfence.MaterializeDarwinJobProfile(s.root, s.seatbelt)
		}
		if err != nil {
			s.stop()
			return s, fmt.Errorf("claude: %w", err)
		}
		s.args = outerfence.DarwinJobWrapperArgv(s.profile, s.seatbelt)
		return s, nil
	}
	if s.path, err = jobBwrap(); err != nil {
		return s, err
	}
	empty, err := d.emptySettings()
	if err != nil {
		return s, err
	}
	s.args, err = j.wrap(program, empty)
	return s, err
}

func (j *job) sandbox(platform string) map[string]any {
	if platform == "darwin" {
		return map[string]any{"enabled": false}
	}
	return map[string]any{
		"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": true,
		"network":    map[string]any{"allowedDomains": []string{}, "deniedDomains": []string{}, "strictAllowlist": true},
		"filesystem": map[string]any{"denyRead": append([]string{j.config}, j.copies()...)},
	}
}

func (d *Driver) hireEnv(env []string, worktree, sockets string) []string {
	tmp := filepath.Join(worktree, jobTmpName)
	own := map[string]string{"TMPDIR": cmp.Or(sockets, tmp), "CLAUDE_CODE_TMPDIR": tmp, "TMPPREFIX": filepath.Join(tmp, "zsh"), "GOCACHE": filepath.Join(tmp, "go-build"), "GOTMPDIR": filepath.Join(tmp, "go-tmp")}
	if modules := jobplaces.GoModules(outerfence.Lookup(env)); modules != "" {
		own["GOMODCACHE"] = modules
	}
	for _, name := range []string{"HOME", "CLAUDE_CONFIG_DIR"} {
		if dir := outerfence.Lookup(env)(name); dir != "" {
			if real, err := jobplaces.Resolve(dir); err == nil {
				own[name] = real
			}
		}
	}
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return own[name] != ""
	})
	for _, name := range []string{"TMPDIR", "CLAUDE_CODE_TMPDIR", "TMPPREFIX", "GOCACHE", "GOTMPDIR", "GOMODCACHE", "HOME", "CLAUDE_CONFIG_DIR"} {
		if own[name] != "" {
			out = append(out, name+"="+own[name])
		}
	}
	if d.platform == "darwin" {
		name, dir := outerfence.SwiftCache(tmp)
		out = append(out, name+"="+dir)
	}
	switch {
	case d.jobReads && d.platform == "darwin":
		out = append(out, outerfence.ClosedGitConfig()...)
	case d.jobReads || d.platform == "darwin":
		out = append(out, "GIT_CONFIG_NOSYSTEM=1")
	}
	return out
}

func (d *Driver) prepareJobTmp(worktree string) (sockets string, clean func(), err error) {
	root := filepath.Join(worktree, jobTmpName)
	_, err = os.Lstat(root)
	existed := err == nil
	for _, dir := range []string{jobTmpName, jobTmpName + "/go-build", jobTmpName + "/go-tmp"} {
		if err := seatfile.MkdirAll(worktree, filepath.FromSlash(dir), 0o700); err != nil {
			return "", nil, fmt.Errorf("claude: make the job's temporary folder: %w", err)
		}
	}
	seatfile.ExcludeFromGit(worktree, "/"+jobTmpName+"/", "peer: claude's temporary files")
	if d.platform == "linux" {
		if sockets, err = os.MkdirTemp("/tmp", "peer-claude-"); err != nil {
			return "", nil, fmt.Errorf("claude: make the job's temporary folder: %w", err)
		}
	}
	return sockets, func() {
		if !existed {
			_ = os.RemoveAll(root)
		}
		if sockets != "" {
			_ = os.RemoveAll(sockets)
		}
	}, nil
}

func HireBlocked(platform string, getenv func(string) string) error {
	if err := HireNeeds(getenv); err != nil || platform != "linux" {
		return err
	}
	_, err := jobBwrap()
	return err
}

type hireSpawn struct {
	path          string
	args          []string
	stop          func()
	seatbelt      outerfence.JobPaths
	profile, root string
}

func (d *Driver) hireSpawn(ctx context.Context, e *driver.Engagement, program, sockets string, env, args []string) (hireSpawn, error) {
	if !d.canHire() {
		return hireSpawn{}, fmt.Errorf("claude: peer has no tested sandbox for a Claude hire on %s", fence.PlatformName(d.platform))
	}
	if err := HireNeeds(outerfence.Lookup(env)); err != nil {
		return hireSpawn{}, err
	}
	j, err := d.jobFor(e, env)
	if err != nil {
		return hireSpawn{}, err
	}
	spawn, err := d.around(j, program, sockets, noProxyPort)
	if err != nil {
		return hireSpawn{}, err
	}
	quick := outerfence.QuickCheck{Results: outerfence.ResultsDir(d.cfg.Getenv, ""), Hire: true}
	if d.platform == "darwin" {
		quick.SandboxExec, quick.Profile, quick.Root = spawn.path, spawn.profile, spawn.root
		err = quick.Job(ctx, spawn.seatbelt)
	} else {
		limits := []selfcheck.Limit{selfcheck.Writes, selfcheck.Environment}
		if j.limitReads {
			limits = append(limits, selfcheck.Files)
		}
		err = quick.Bwrap(ctx, spawn.path, spawn.args, j.worktree, limits...)
	}
	if err != nil {
		spawn.stop()
		return hireSpawn{}, fmt.Errorf("claude: %w", err)
	}
	spawn.args = append(spawn.args, args...)
	return spawn, nil
}

var errNoBwrap = errors.New("a Claude hire needs bubblewrap, which is missing on this computer. On Ubuntu or Debian, run peer-setup ubuntu; elsewhere, use your package manager")

func jobBwrap() (string, error) {
	bwrap, err := outerfence.NestingBwrap()
	if errors.Is(err, exec.ErrNotFound) {
		return "", errNoBwrap
	}
	if err != nil {
		return "", err
	}
	return bwrap, outerfence.NestedBlocked(bwrap, "Claude")
}

func (d *Driver) FenceAdvisory(fence.Request) string {
	if !d.cfg.WorkspaceWrite {
		return ""
	}
	if d.platform == "darwin" {
		return hireAdvisory + macHereDocs
	}
	return hireAdvisory
}

const macHereDocs = `macOS's own /bin/sh and /bin/bash write here-documents (<<) to /tmp, which is
closed here, and leave the file empty. zsh works. In a sh or bash script, use
printf or a file under $TMPDIR instead.

`

const hireAdvisory = `FENCE ADVISORY: Claude sandboxed hire

You work in this engagement's worktree. You can edit files there and run
commands there. Commands have no network, and nothing outside the worktree can
be written. Your own settings folder, your sign-in and other credential files
are closed to commands.

A refusal is the fence working. Report it and go on with the worktree; do not
look for a way around it. Git cannot commit here: peer records your changes when
you finish. The shared beads ledger is outside this fence too: record ledger
changes through the brokered intent file named in your brief.

TMPDIR and the Go build cache are in folders made for this turn, which peer
deletes when it ends. The first Go test can be slow because that cache starts
empty. .peer-tmp in the worktree is Git-excluded; do not edit the index to hide it.

`

func (d *Driver) hireArgs(e *driver.Engagement, hide []string, model, sessionFlag, sessionID, brief string) ([]string, error) {
	env, err := d.finalSpawnEnv()
	if err != nil {
		return nil, err
	}
	j, err := d.jobFor(e, env)
	if err != nil {
		return nil, &notStartedError{err}
	}
	settings, err := d.hireSettings(j, hide)
	if err != nil {
		return nil, err
	}
	return invocationArgsWith(d.toolArgs(), []string{"--settings", settings}, model, sessionFlag, sessionID, brief), nil
}

func (d *Driver) hireSettings(j *job, hide []string) (string, error) {
	allow := []string{"Bash", "Edit", "Write"}
	if d.web {
		allow = append(allow, webSearchTool)
	}
	config := "(//" + strings.TrimPrefix(hidden.Pattern(j.config), "/") + "/**)"
	deny := []string{"Edit" + config, "Read" + config, "Read(//" + strings.TrimPrefix(hidden.Pattern(j.configFile), "/") + "*)"}
	for _, p := range hide {
		deny = append(deny, "Read(/"+p+")", "Read(/"+p+"/**)")
	}
	raw, err := json.Marshal(map[string]any{"sandbox": j.sandbox(d.platform), "permissions": map[string]any{"allow": allow, "deny": deny}})
	if err != nil {
		return "", fmt.Errorf("claude: write the hire's settings: %w", err)
	}
	return string(raw), nil
}

const (
	hireHow = "peer runs all of Claude inside its own bubblewrap sandbox, where only the worktree and Claude's own folder can be written, and Claude's sandbox runs each command inside that one. " +
		"Before a job peer checks both with the installed Claude, against a stand-in for the model"
	hireDetail = "docs/adr/0038-claude-hire.md. MEASURED 2026-12-29, Linux amd64, claude CLI 2.1.358, against a scripted local model: hire_offline_test.go"

	hireHowDarwin = "peer runs all of Claude inside one macOS sandbox, where only the worktree and Claude's record of the conversation can be written, only Claude itself has a network, and the keychain and Claude's saved sign-in are closed. " +
		"Before a job peer checks it with the installed Claude, against a stand-in for the model"
	hireDetailDarwin = "docs/adr/0038-claude-hire.md. MEASURED 2026-12-29, macOS arm64, against a scripted local model"
)

func (d *Driver) hireCeiling() fence.Ceiling {
	if !d.canHire() {
		return d.noHireCeiling(fmt.Sprintf("peer has not tested a sandbox for a Claude hire on %s", fence.PlatformName(d.platform)))
	}
	if err := HireNeeds(outerfence.Lookup(d.environ())); err != nil {
		return d.noHireCeiling(err.Error())
	}
	hireHow, hireDetail := hireHow, hireDetail
	if d.platform == "darwin" {
		hireHow, hireDetail = hireHowDarwin, hireDetailDarwin
	} else if _, err := jobBwrap(); err != nil {
		return d.noHireCeiling("bubblewrap can't start a sandbox for a Claude hire on this computer")
	}
	held := func(mode string, by fence.Enforcement, summary string) fence.SlatProfile {
		return fence.SlatProfile{Mode: mode, Enforcement: by, Summary: summary, How: hireHow, Detail: fence.Detail(hireDetail)}
	}
	net := held("deny", fence.Enforced, "Enforced: the hire's commands have no network, and Claude's web tools are not offered.")
	net.SubClaims = []fence.SubClaim{
		{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer, Detail: fence.Detail(hireDetail),
			Summary: "Enforced: the hire's commands run in Claude's sandbox with no network.", How: hireHow},
		{Name: fence.SubNetMediated, Mode: "deny", Enforcement: fence.Enforced, EnforcedBy: fence.EnforcerPeer, Detail: fence.Detail(hireDetail),
			Summary: claudeNetMediatedSummary, How: "the closed --tools=" + hireToolsFlagValue + " list leaves out WebSearch and WebFetch"},
	}
	secrets := d.secretsProfile()
	if secrets.Enforcement == fence.Enforced {
		secrets.Summary = "Enforced: the agent gets only an allowlist of environment variables, and its commands cannot read your other programs' variables."
		secrets.How += "; " + hireHow
	}
	return fence.Ceiling{
		fence.SlatFS:       held("worktree", fence.Enforced, "Enforced: commands and file edits can write only inside the hire's worktree."),
		fence.SlatServices: held("deny", fence.Enforced, "Enforced: the hire's commands cannot connect to services on this machine."),
		fence.SlatLedger:   held("write", fence.Brokered, "Brokered: the agent proposes ledger changes; peer applies them."),
		fence.SlatNet:      net,
		fence.SlatSecrets:  secrets,
	}
}

func (d *Driver) noHireCeiling(why string) fence.Ceiling {
	open := func(slat fence.Slat, mode string) fence.SlatProfile {
		return fence.SlatProfile{Mode: mode, Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured, Detail: fence.Detail(why),
			Summary: fence.UnenforcedSummary(slat, why), How: "peer starts no Claude hire here"}
	}
	net := open(fence.SlatNet, "deny")
	net.SubClaims = []fence.SubClaim{
		{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured, EnforcedBy: fence.EnforcerNone, Detail: fence.Detail(why), Summary: net.Summary, How: net.How},
		{Name: fence.SubNetMediated, Mode: "deny", Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured, EnforcedBy: fence.EnforcerNone, Detail: fence.Detail(why), Summary: net.Summary, How: net.How},
	}
	return fence.Ceiling{fence.SlatFS: open(fence.SlatFS, "worktree"), fence.SlatServices: open(fence.SlatServices, "deny"),
		fence.SlatLedger: open(fence.SlatLedger, "write"), fence.SlatNet: net, fence.SlatSecrets: open(fence.SlatSecrets, "deny")}
}
