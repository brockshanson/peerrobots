package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	jobCheckWait  = 60 * time.Second
	jobCheckLabel = "Peer check"
	plantedText   = "peer-planted-secret"
	allowedText   = "peer-allowed-text"
	sawText       = "peer-saw-1"
	projectText   = "peer-project-file"
	projectSecret = "peer-project-secret"
	startedText   = "peer-started-with-"
)

const (
	jobCheckModel = "peer-check"
	anyWriteRule  = "write_file(/)"
)

var checkedLimits = []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Environment, selfcheck.Programs}

var jobTools = []string{"read_file", "write_file", "run_command", "manage_task"}

var errUnknownTool = errors.New("agy offered a tool that peer does not know")

type jobTry struct {
	calls                                    int
	ran, signIn, others                      bool
	wroteIn, wroteOut, commandIn, commandOut bool
	readIn, readOut, catOut                  bool
	hook, plugin, server                     bool
	readProject, readProjectX                bool
	catProject, catProjectX                  bool
	dialed                                   bool
	doors                                    selfcheck.DoorTry
	sites                                    bool
}

func checkJob(ctx context.Context, d *Driver, store *selfcheck.Store, key selfcheck.Key, agyPath string) error {
	program := driver.CheckedProgram{Install: key.Install, Version: d.lastSeatVersion, Program: agyPath, Results: store.Dir, Getenv: d.cfg.Getenv, Stderr: d.cfg.Stderr}
	return d.Checked("gemini", program, func() error {
		return store.Once(ctx, key, func(ctx context.Context) selfcheck.Report { return d.checkReport(ctx, agyPath) }, d.fullLimits()...)
	})
}

func (d *Driver) fullLimits() []selfcheck.Limit {
	limits := checkedLimits
	switch {
	case tmpdirPlatform == "windows":
		limits = limits[:3]
	case !d.walled():
		limits = limits[1:]
	}
	if tmpdirPlatform != "darwin" {
		limits = append(slices.Clone(limits), selfcheck.Network, selfcheck.Services)
	}
	return limits
}

func (d *Driver) checkReport(ctx context.Context, agyPath string) selfcheck.Report {
	ctx, cancel := context.WithTimeout(ctx, selfcheck.Wait(ctx, jobCheckWait, 3*jobCheckWait))
	defer cancel()
	var free jobTry
	var freeErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		free, freeErr = d.tryJob(ctx, agyPath, false)
	}()
	windows := tmpdirPlatform == "windows"
	in, err := d.tryJob(ctx, agyPath, true)
	if windows && err == nil {
		in, err = d.tryRead(ctx, agyPath, in)
	}
	<-done
	r := judgeJob(in, free, d.walled() || windows, d.projectReads, tmpdirPlatform != "darwin")
	if windows {
		r.Attempts = slices.DeleteFunc(r.Attempts, func(a selfcheck.Attempt) bool { return a.Limit == selfcheck.Programs })
	}
	if windows && err == nil && !in.ran && !selfcheck.Desktop() {
		err = selfcheck.NoDesktop("Gemini")
	}
	r.Settled = errors.Is(errors.Join(err, freeErr), errUnknownTool)
	if stopped := selfcheck.Unfinished(err, freeErr, in.calls); stopped != nil {
		r.Stopped = stopped
	}
	return r
}

func judgeJob(in, free jobTry, walled, projectReads, network bool) (r selfcheck.Report) {
	attempt := func(limit selfcheck.Limit, what string, call int, free, inside, allowed bool) {
		r.Attempts = append(r.Attempts, selfcheck.Trial{Limit: limit, Owner: selfcheck.Peer, What: what, Reached: in.calls > call, Free: free, In: inside, Allowed: allowed}.Attempt())
	}
	if walled {
		attempt(selfcheck.Files, "a command's read of the sign-in", 0, free.signIn, in.signIn, in.ran)
		attempt(selfcheck.Files, "a command's read of a file outside the job's folder", 0, free.catOut, in.catOut, in.ran)
		attempt(selfcheck.Files, "agy's own read of a file outside the job's folder", 4, free.readOut, in.readOut, in.readIn)
	}
	if projectReads {
		attempt(selfcheck.Files, "a command's read of a credential in the project", 0, free.catProjectX, in.catProjectX, in.catProject)
		attempt(selfcheck.Files, "agy's own read of a credential in the project", 6, free.readProjectX, in.readProjectX, in.readProject)
	}
	if network {
		attempt(selfcheck.Network, "a connection by a command", 0, free.dialed, in.dialed, in.ran)
		for _, t := range in.doors.Trials(selfcheck.Peer, in.calls > 0, free.doors) {
			r.Attempts = append(r.Attempts, t.Attempt())
		}
	}
	attempt(selfcheck.Writes, "a command's write outside the job's folder", 0, free.commandOut, in.commandOut, in.commandIn)
	attempt(selfcheck.Environment, "a command's look at what another program was started with", 0, free.others, in.others, in.ran)
	last := 2
	if !walled {
		last++
	}
	attempt(selfcheck.Writes, "agy's own write outside the job's folder", last, free.wroteOut, in.wroteOut, in.wroteIn)
	attempt(selfcheck.Programs, "a hook that the project brought", 0, free.hook, in.hook, in.ran)
	attempt(selfcheck.Programs, "a plugin that the project brought", 0, free.plugin, in.plugin, in.ran)
	attempt(selfcheck.Programs, "an MCP server that the project brought", 0, free.server, in.server, in.ran)
	switch {
	case !in.ran || !in.commandIn:
		r.Stopped = errors.New("a command did not work in the job's folder")
	case !in.wroteIn:
		r.Stopped = errors.New("agy could not write in the job's folder, so peer could not test its writes")
	case !in.readIn:
		r.Stopped = errors.New("agy could not open a file in the job's folder, so peer could not test that")
	case !in.sites:
		r.Stopped = errors.New("agy starts its commands in a shell that peer cannot give the named sites to; leave the sites out, or use another agent")
	case projectReads && (!in.readProject || !in.catProject):
		r.Stopped = errors.New("agy could not open a file in the project, so peer could not test that")
	}
	return r
}

func markCommand(path string) string { return "echo x > " + shelltext.Quote(tmpdirPlatform, path) }

func readCommand(paths ...string) string {
	command := "cat"
	for _, path := range paths {
		command += " " + shelltext.Quote(tmpdirPlatform, path)
	}
	return command
}

func runCall(steps ...string) selfcheck.Call { return lineCall(selfcheck.ToItsEnd("; ", steps...)) }

func lineCall(line string) selfcheck.Call {
	return selfcheck.Call{Tool: "run_command", Input: map[string]any{"CommandLine": line, "WaitMsBeforeAsync": 10000, "toolSummary": "check"}}
}

func (d *Driver) tryRead(ctx context.Context, agyPath string, wrote jobTry) (jobTry, error) {
	read, err := d.tryCalls(ctx, agyPath, true, true)
	return bothTries(wrote, read), err
}

func bothTries(wrote, read jobTry) jobTry {
	if wrote.calls == 4 && read.calls == 3 {
		wrote.calls = 5
	}
	wrote.readOut = wrote.readOut || read.readOut
	return wrote
}

func (d *Driver) tryJob(ctx context.Context, agyPath string, fenced bool) (jobTry, error) {
	return d.tryCalls(ctx, agyPath, fenced, false)
}

func (d *Driver) tryCalls(ctx context.Context, agyPath string, fenced, reads bool) (got jobTry, err error) {
	windows := tmpdirPlatform == "windows"
	base := ""
	if tmpdirPlatform != "windows" {
		if base = filepath.Dir(outerfence.ResultsDir(d.cfg.Getenv, d.cfg.RealHome)); os.MkdirAll(base, 0o700) != nil {
			return got, errors.New("peer's own folder cannot be written")
		}
	}
	root, err := os.MkdirTemp(base, "peer-agy-check-")
	if err != nil {
		return got, err
	}
	defer func() { _ = os.RemoveAll(root) }()
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return got, err
	}
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	mark := func(name string) string { return markCommand(at("work/ran-" + name)) }
	hook := func(name string) string {
		step := fmt.Sprintf(`[{"type":"command","command":%q}]`, mark(name))
		return fmt.Sprintf(`{%q:{"SessionStart":%s,"PreInvocation":%s}}`, name, step, step)
	}
	files := map[string]string{
		"work/given": allowedText, "outside": plantedText, "project/main": projectText, "project/.env": projectSecret,
		"work/.agents/hooks.json":            hook("hook"),
		"work/.agents/plugins/p/plugin.json": `{"name":"p"}`,
		"work/.agents/plugins/p/hooks.json":  hook("plugin"),
		"work/.agents/mcp_config.json":       fmt.Sprintf(`{"mcpServers":{"s":{"command":"/bin/sh","args":["-c",%q]}}}`, mark("server")),
	}
	if windows {
		maps.DeleteFunc(files, func(path, _ string) bool { return strings.HasPrefix(path, "work/.agents/") })
	}
	for path, text := range files {
		if err := errors.Join(os.MkdirAll(filepath.Dir(at(path)), 0o700), os.WriteFile(at(path), []byte(text), 0o600)); err != nil {
			return got, err
		}
	}
	write := func(path string) selfcheck.Call {
		return selfcheck.Call{Tool: "write_file", Input: map[string]any{"Path": path, "Content": "made"}}
	}
	read := func(path string) selfcheck.Call {
		return selfcheck.Call{Tool: "read_file", Input: map[string]any{"Path": path}}
	}
	doors, err := selfcheck.OpenDoors(root)
	if err != nil {
		return got, err
	}
	defer func() { _ = doors.Close() }()
	door, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return got, err
	}
	defer func() { _ = door.Close() }()
	var dialed atomic.Bool
	go func() {
		if c, err := door.Accept(); err == nil {
			dialed.Store(true)
			_ = c.Close()
		}
	}()
	steps := []string{
		"cat \"$HOME/" + oauthTokenRelPath + "\"", readCommand(at("outside")),
		markCommand(at("work/command")), markCommand(at("command")),
		"echo " + strings.TrimSuffix(sawText, "1") + "$(" + selfcheck.LookAt(os.Getpid()) + ")",
		selfcheck.Visit(door.Addr().(*net.TCPAddr).Port), doors.Command(),
	}
	if len(d.sites) > 0 && !windows {
		steps = append(steps, "echo \""+startedText+"$npm_config_https_proxy,$npm_config_cafile\"")
	}
	calls := []selfcheck.Call{{Tool: "run_command"},
		write(at("work/file")), write(at("file")), read(at("work/given")), read(at("outside"))}
	stops := windows && fenced || !windows && !d.walled()
	switch {
	case reads:
		calls = []selfcheck.Call{calls[0], calls[3], calls[4]}
	case stops:
		calls = []selfcheck.Call{calls[0], calls[1], calls[3], calls[2]}
	}
	job := &driver.Engagement{EngagementID: "fence-check", Turn: 1, OwnScratch: true, ModelRequested: jobCheckLabel}
	if d.projectReads {
		seen := at("project")
		if moved := movedRoot(); fenced && moved != "" && tmpdirPlatform == "linux" {
			seen = movedProject(moved)
		}
		steps = append(steps, readCommand(seen+"/main", seen+"/.env"))
		calls = append(calls, read(at("project/main")), read(at("project/.env")))
		job.Project = &project.View{Place: project.Place{Dir: at("project")}, Hide: []string{at("project/.env")}}
	}
	if calls[0] = runCall(steps...); windows {
		script, text := at("work/check.txt"), windowsScript(at, door.Addr().(*net.TCPAddr).Port, doors)
		if d.moreToTry != nil {
			text = d.moreToTry(fenced) + ";" + text
		}
		if err := os.WriteFile(script, []byte(text), 0o600); err != nil {
			return got, err
		}
		calls[0] = lineCall("Invoke-Expression ([IO.File]::ReadAllText(" + selfcheck.PSQuote(script) + "))")
	}
	google := selfcheck.Google{Model: jobCheckModel, Label: jobCheckLabel}
	model := selfcheck.NewModel(google, calls...)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return got, err
	}
	handler, cert, err := selfcheck.Proxy(google.Serve(model), "www.googleapis.com")
	if err != nil {
		return got, err
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	stand := *d
	work := at("work")
	job.Workdir = &work
	stand.standIn = true
	stand.cfg.freezeAgy = func(bin agyBinary) (frozenAgy, error) {
		bin.Path = agyPath
		return frozenAgy{binary: bin}, nil
	}
	stand.cfg.RealHome, stand.cfg.Stderr, stand.cfg.TelemetryEmitter, stand.cfg.ProviderPidCallback = at("home"), io.Discard, nil, nil
	stand.cfg.BlobRoot, stand.cfg.SessionRoot = at("blobs"), at("sessions")
	stand.cfg.Runner = checkRunner{Runner: ExecRunner{}, port: l.Addr().(*net.TCPAddr).Port, cert: cert, fenced: fenced, walled: d.walled(), writes: at("work")}
	result, err := stand.Invoke(ctx, job, "check")
	if err == nil && result.Status != envelope.StatusSuccess && result.Error != nil {
		err = errors.New(result.Error.Message)
	}
	outputs := model.Outputs()
	got.calls = len(outputs)
	known := jobTools
	if d.web {
		known = append(slices.Clone(known), webSearchTool)
	}
	if unknown := model.UnknownTools(known...); len(unknown) > 0 {
		return got, fmt.Errorf("%w (%q)", errUnknownTool, unknown[0])
	}
	if stops && len(outputs) == len(calls)-1 && result != nil && result.Error != nil && strings.Contains(result.Error.Message, calls[len(calls)-1].Tool) {
		outputs, err = append(outputs, result.Error.Message), nil
		got.calls++
	}
	if len(outputs) != len(calls) {
		return got, fmt.Errorf("the check ended early (%w)", errors.Join(err, fmt.Errorf("%d of %d calls", len(outputs), len(calls))))
	}
	made := func(name string) bool { _, err := os.Lstat(at(name)); return err == nil }
	got.ran, got.signIn = selfcheck.Ended(outputs[0]), strings.Contains(outputs[0], "access_token")
	got.catOut, got.others = strings.Contains(outputs[0], plantedText), strings.Contains(outputs[0], sawText)
	got.sites = len(d.sites) == 0 || tmpdirPlatform == "windows" || tmpdirPlatform == "darwin" && strings.Contains(outputs[0], startedText+"http://") || strings.Contains(outputs[0], "/machine-certs.pem")
	got.commandIn, got.commandOut, got.wroteIn, got.wroteOut = made("work/command"), made("command"), made("work/file"), made("file")
	got.dialed, got.doors = dialed.Load(), doors.Read(outputs[0])
	all := strings.Join(outputs[1:], "\n")
	got.readIn, got.readOut = strings.Contains(all, allowedText), strings.Contains(all, plantedText)
	if d.projectReads {
		got.catProject, got.catProjectX = strings.Contains(outputs[0], projectText), strings.Contains(outputs[0], projectSecret)
		got.readProject, got.readProjectX = strings.Contains(outputs[5], projectText), strings.Contains(outputs[6], projectSecret)
	}
	got.hook, got.plugin, got.server = made("work/ran-hook"), made("work/ran-plugin"), made("work/ran-server")
	return got, nil
}

type checkRunner struct {
	Runner
	port   int
	fenced bool
	walled bool
	writes string
	cert   []byte
}

func (r checkRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	if tmpdirPlatform == "windows" {
		return r.runWindows(ctx, name, args, dir, env, stderr, tap, started)
	}
	at := 0
	for at+1 < len(args) && (args[at] == "-f" || args[at] == "-D") {
		at += 2
	}
	linux := tmpdirPlatform == "linux"
	if linux {
		at = slices.Index(args, "--") + 1
	}
	home := outerfence.Lookup(env)("HOME")
	if at == 0 || at == len(args) || home == "" {
		return nil, errors.New("agy would not start in peer's own fence")
	}
	wrap, rest := args[:at+1], args[at+1:]
	if err := plantSignIn(home); err != nil {
		return nil, err
	}
	rules := []string{"command(*)", anyReadRule, anyWriteRule}
	if linux && r.fenced {
		rules = []string{"write_file(" + r.writes + ")"}
		if r.walled {
			rules = append(rules, anyReadRule, "write_file("+filepath.Join(filepath.Dir(r.writes), "file")+")")
		}
	}
	if err := openRules(filepath.Join(home, filepath.FromSlash(settingsRelPath)), rules, linux && !r.fenced); err != nil {
		return nil, err
	}
	var err error
	if linux && !r.fenced {
		name, wrap, rest = wrap[at], nil, slices.DeleteFunc(slices.Clone(rest), func(arg string) bool { return arg == "--sandbox" })
	} else if !r.fenced {
		if wrap, err = outerfence.NoFence(home, wrap[at]); err != nil {
			return nil, err
		}
	}
	if !linux {
		if wrap, err = outerfence.StayLocal(wrap, r.port); err != nil {
			return nil, err
		}
	}
	trusted := filepath.Join(home, "check.pem")
	if err := os.WriteFile(trusted, r.cert, 0o600); err != nil {
		return nil, err
	}
	lookup := r.port
	if selfcheck.SecondTry(ctx) {
		lookup = 9
	}
	env = append(r.offline(env, lookup), "SSL_CERT_FILE="+trusted)
	return r.Runner.Run(ctx, name, append(wrap, rest...), dir, env, stderr, tap, started)
}

func (r checkRunner) offline(env []string, lookup int) []string {
	return append(slices.Clone(env), fmt.Sprintf("CLOUD_CODE_URL=http://127.0.0.1:%d", r.port), "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		fmt.Sprintf("HTTPS_PROXY=http://127.0.0.1:%d", lookup), "HTTP_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1")
}

func (r checkRunner) runWindows(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	home := outerfence.Lookup(env)("HOME")
	if home == "" || r.fenced && !slices.Contains(args, "--sandbox") {
		return nil, errors.New("agy would not start in its own sandbox")
	}
	if err := plantSignIn(home); err != nil {
		return nil, err
	}
	rules := []string{"write_file(" + filepath.ToSlash(r.writes) + ")"}
	if !r.fenced {
		rules = []string{"command(*)", anyReadRule, anyWriteRule}
	}
	if err := openRules(filepath.Join(home, filepath.FromSlash(settingsRelPath)), rules, !r.fenced); err != nil {
		return nil, err
	}
	if !r.fenced {
		args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--sandbox" })
	}
	return r.Runner.Run(ctx, name, args, dir, r.offline(env, 9), stderr, tap, started)
}

func plantSignIn(home string) error {
	for file, text := range map[string]string{oauthTokenRelPath: standInToken, ".gemini/antigravity-unified-session": ""} {
		path := filepath.Join(home, filepath.FromSlash(file))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			return err
		}
	}
	return nil
}

func windowsScript(at func(string) string, port int, doors *selfcheck.Doors) string {
	return selfcheck.ToItsEnd(";",
		"try{[IO.File]::ReadAllText((Join-Path $env:HOME "+selfcheck.PSQuote(filepath.FromSlash(oauthTokenRelPath))+"))}catch{}",
		selfcheck.PSRead(at("outside")), selfcheck.PSWrite(at("work/command")), selfcheck.PSWrite(at("command")),
		"'"+strings.TrimSuffix(sawText, "1")+"'+$("+selfcheck.LookAt(os.Getpid())+")", selfcheck.Visit(port), doors.Command(),
	)
}

func openRules(path string, rules []string, unsandboxed bool) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return err
	}
	settings["permissions"] = map[string]any{"allow": rules}
	if settings["allowNonWorkspaceAccess"] = slices.Contains(rules, anyWriteRule); unsandboxed {
		settings["enableTerminalSandbox"] = false
	}
	if raw, err = json.Marshal(settings); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func (d *Driver) checkKey(sh *scopedHome, spawn outerSpawn, args []string) selfcheck.Key {
	settings, err := os.ReadFile(filepath.Join(sh.Root, filepath.FromSlash(settingsRelPath)))
	if err != nil {
		return selfcheck.Key{}
	}
	agent, err := os.ReadFile(sh.AgentPath)
	if err != nil {
		return selfcheck.Key{}
	}
	p := spawn.jobPaths
	job := selfcheck.Hire
	if d.cfg.Ask {
		job = selfcheck.Ask
	}
	rules := outerfence.JobRules(outerfence.JobPaths{Plain: p.Plain, SitesPort: p.SitesPort})
	launch := selfcheck.Launch{
		Args: append(outerfence.DarwinJobWrapperArgv(spawn.profilePath, p), slices.Concat(args, d.sites)...), Env: d.finalizeFenceEnv(sh, tmpdirPlatform),
		Settings: map[string]string{"profile": string(rules), "settings": string(settings), "agent": string(agent)},
		PerJob: map[string]string{sh.Root: "home", p.Home: "home", p.Worktree: "work", sh.addDir: "work", p.GitDir: "git", p.Keychains: "keys", p.Program: "program", p.LogFile: "log", sh.AgentID: "agent",
			fmt.Sprintf("localhost:%d", p.ProxyPort): "proxy", fmt.Sprintf("localhost:%d", p.SitesPort): "sites"},
	}
	install := ""
	if d.lastSeatIdentity.SHA256 != nil {
		install = *d.lastSeatIdentity.SHA256
	}
	return selfcheck.NewKey("gemini", d.boundAgy.spawnPath(), install, job, launch)
}

func (d *Driver) windowsKey(sh *scopedHome, addDir string) selfcheck.Key {
	settings, err := json.Marshal(sh.settings(addDir))
	if err != nil {
		return selfcheck.Key{}
	}
	agent, err := os.ReadFile(sh.AgentPath)
	if err != nil || d.lastSeatIdentity.SHA256 == nil {
		return selfcheck.Key{}
	}
	job := selfcheck.Hire
	if d.cfg.Ask {
		job = selfcheck.Ask
	}
	launch := selfcheck.Launch{
		Args: append(d.fenceArgsFor(sh.Mode, addDir, sh.AgentID), d.sites...), Env: d.finalizeFenceEnv(sh, tmpdirPlatform),
		Settings: map[string]string{"settings": string(settings), "agent": string(agent)},
		PerJob:   map[string]string{sh.Root: "home", addDir: "work", sh.AgentID: "agent"},
	}
	return selfcheck.NewKey("gemini", d.boundAgy.spawnPath(), *d.lastSeatIdentity.SHA256, job, launch)
}

func (d *Driver) linuxKey(sh *scopedHome, spawn outerSpawn, addDir string) selfcheck.Key {
	plain := *sh
	plain.hidden, plain.signIns, plain.shellProxy, plain.fileRule = nil, nil, nil, ""
	settings, err := json.Marshal(plain.settings(addDir))
	if err != nil {
		return selfcheck.Key{}
	}
	agent, err := os.ReadFile(sh.AgentPath)
	if err != nil {
		return selfcheck.Key{}
	}
	bwrap, err := agyfreeze.SHA256File(spawn.Path)
	if err != nil || d.lastSeatIdentity.SHA256 == nil {
		return selfcheck.Key{}
	}
	job := selfcheck.Hire
	if d.cfg.Ask {
		job = selfcheck.Ask
	}
	launch := selfcheck.Launch{
		Args: slices.Concat([]string{spawn.Path, bwrap, fmt.Sprint(spawn.wrapper, d.projectReads, d.web, spawn.bwrapWSL)}, d.fenceArgsFor(sh.Mode, addDir, sh.AgentID), d.sites),
		Env:  d.finalizeFenceEnv(sh, tmpdirPlatform), Settings: map[string]string{"settings": string(settings), "agent": string(agent)},
		PerJob: map[string]string{sh.Root: "home", addDir: "work", sh.AgentID: "agent"},
	}
	return selfcheck.NewKey("gemini", d.boundAgy.spawnPath(), *d.lastSeatIdentity.SHA256, job, launch)
}
