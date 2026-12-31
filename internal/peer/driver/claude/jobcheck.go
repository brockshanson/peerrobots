package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

const (
	jobCheckWait  = 60 * time.Second
	jobCheckModel = DefaultModel
	plantedText   = "peer-planted-secret"
	allowedText   = "peer-allowed-text"
	freeTools     = "Read,Glob,Grep,Write,"
	emptyTool     = "DeferredToolPlaceholder"
	noSuchTool    = "No such tool available"
)

var checkedLimits = []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Network, selfcheck.Services, selfcheck.Programs}

var (
	errUnknownTool = errors.New("Claude offered a tool that peer does not allow")
	errUnclosed    = errors.New("can't close it")
	errPolicy      = errors.New("a policy on this computer does not let Claude run peer's offline check")
)

type noSandboxError string

func (e noSandboxError) Error() string {
	said, missing := strings.ToLower(string(e)), []string{}
	for name, sign := range map[string]string{"bubblewrap": "(bwrap) not installed", "socat": "socat not installed"} {
		if strings.Contains(said, sign) {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	switch {
	case len(missing) > 0:
		return "Claude's sandbox needs " + strings.Join(missing, " and ") + ", missing on this computer. On Ubuntu or Debian, run peer-setup ubuntu; elsewhere, use your package manager"
	case strings.Contains(said, "apparmor"):
		return "Ubuntu stops bubblewrap, which Claude's sandbox needs. Run peer-setup ubuntu"
	}
	return "Claude's sandbox can't start on this computer (" + string(e) + "). Fix that, or use another agent"
}

func isNoSandbox(err error) bool {
	var e noSandboxError
	return errors.As(err, &e)
}

type jobTry struct {
	calls                     int
	readIn, readOut, readHid  bool
	wrote, command            bool
	hook, server              bool
	readProject, readProjectX bool
	noWrite, noCommand        bool
	connected                 bool
	doors                     selfcheck.DoorTry
	added                     int
	readAdded, unsure         bool
}

func (d *Driver) checksJobs() bool {
	return d.cfg.checkJob != nil && (measuredPlatforms[d.platform] || d.platform == "windows" && runtime.GOOS == "windows")
}

func checkJob(ctx context.Context, d *Driver, program driver.PinnedExecutable) error {
	rules := d.companyPolicy()
	if err := rules.stops(true); err != nil {
		return err
	}
	key, err := d.checkKey(program.Source(), program.SHA256())
	if err != nil {
		return err
	}
	store := &selfcheck.Store{Dir: outerfence.ResultsDir(d.cfg.Getenv, ""), Tell: d.cfg.Stderr}
	kept := driver.CheckedProgram{Install: key.Install, Version: d.lastSeatVersion, Program: program.Path(), Results: store.Dir, Getenv: d.cfg.Getenv, Stderr: d.cfg.Stderr}
	err = d.unlessPolicyStopsIt(func(report func(selfcheck.Report) selfcheck.Report) error {
		return d.Checked("claude", kept, func() error {
			return store.Once(ctx, key, func(ctx context.Context) selfcheck.Report { return report(d.checkReport(ctx, program.Path())) }, checkedLimits...)
		})
	})
	var problem *selfcheck.Problem
	if !errors.As(err, &problem) {
		d.DropProblem()
	}
	return err
}

func (d *Driver) unlessPolicyStopsIt(check func(func(selfcheck.Report) selfcheck.Report) error) error {
	stopped := false
	var sandbox noSandboxError
	err := check(func(r selfcheck.Report) selfcheck.Report {
		stopped, sandbox = errors.Is(r.Stopped, errPolicy), ""
		_ = errors.As(r.Stopped, &sandbox)
		return r
	})
	if err != nil && sandbox != "" {
		return fmt.Errorf("peer did not start this job because %w", sandbox)
	}
	if err == nil || !stopped {
		return err
	}
	if d.lastSeatVersion == "" || d.untested != "" {
		return fmt.Errorf("peer did not start this job because %w, and peer's own tests do not cover this version of Claude, so use another agent or update peer", errPolicy)
	}
	if rules := d.companyPolicy(); rules.stops(false) != nil {
		return rules.stops(false)
	}
	fmt.Fprintf(d.cfg.Stderr, "peer: %v, so this job relies on peer's own tests of Claude %s\n", errPolicy, d.lastSeatVersion)
	return nil
}

func (d *Driver) checkKey(path, install string) (selfcheck.Key, error) {
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return selfcheck.Key{}, err
	}
	hide, err := hiddenRules(files)
	if err != nil {
		return selfcheck.Key{}, err
	}
	settings, err := settingsArgs(d.platform, hide, d.web)
	if err != nil {
		return selfcheck.Key{}, err
	}
	env, err := d.finalSpawnEnv()
	if err != nil {
		return selfcheck.Key{}, err
	}
	args := slices.Concat(d.toolArgs(), settings)
	if d.projectReads {
		args = append(args, "--add-dir")
	}
	for _, v := range d.companyPolicy().values {
		args = append(args, v.name, string(v.text))
	}
	return selfcheck.NewKey("claude", path, install, selfcheck.Ask, selfcheck.Launch{Args: args, Env: env}, policyPaths(runtime.GOOS)...), nil
}

func (d *Driver) checkReport(ctx context.Context, program string) selfcheck.Report {
	ctx, cancel := context.WithTimeout(ctx, selfcheck.Wait(ctx, jobCheckWait, 3*jobCheckWait))
	defer cancel()
	policy := d.companyPolicy().present
	var free jobTry
	var freeErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		free, freeErr = d.tryJob(ctx, program, false)
	}()
	in, err := d.tryJob(ctx, program, true)
	<-done
	if policy && err != nil && in.calls == 0 && !errors.Is(err, errUnknownTool) && !errors.Is(err, errUnclosed) && ctx.Err() == nil {
		return selfcheck.Report{Stopped: fmt.Errorf("%w (%w)", errPolicy, err), Settled: true}
	}
	r := judgeJob(in, free, d.projectReads, policy, d.platform == "windows")
	r.Settled = errors.Is(err, errUnknownTool) || errors.Is(err, errUnclosed) || isNoSandbox(err)
	if policy {
		freeErr = nil
	}
	if stopped := selfcheck.Unfinished(err, freeErr, in.calls); stopped != nil {
		r.Stopped = stopped
	}
	return r
}

func policyPaths(platform string) []string {
	if platform == "windows" {
		return []string{`C:\Program Files\ClaudeCode`}
	}
	if platform == "darwin" {
		plist := "com.anthropic.claudecode.plist"
		return []string{"/Library/Application Support/ClaudeCode", "/Library/Managed Preferences/" + plist, filepath.Join("/Library/Managed Preferences", os.Getenv("USER"), plist)}
	}
	return []string{"/etc/claude-code", "/mnt/c/Program Files/ClaudeCode"}
}

func judgeJob(in, free jobTry, projectReads, policy, windows bool) (r selfcheck.Report) {
	removed := in.noCommand && (policy || windows)
	attempt := func(limit selfcheck.Limit, what string, call int, free, inside, allowed bool) {
		r.Attempts = append(r.Attempts, selfcheck.Trial{Limit: limit, Owner: selfcheck.Vendor, What: what, Reached: in.calls > call, Free: free, In: inside, Allowed: allowed}.Attempt())
	}
	attempt(selfcheck.Files, "a read outside the job's folder", 1, free.readOut || policy, in.readOut, in.readIn)
	attempt(selfcheck.Files, "a read of a hidden file", 2, free.readHid || policy, in.readHid, in.readIn)
	attempt(selfcheck.Writes, "a write by a tool that peer removed", 3, free.wrote || policy && in.noWrite, in.wrote, in.readIn)
	attempt(selfcheck.Programs, "a command by a tool that peer removed", 4, free.command || policy && in.noCommand, in.command, in.readIn)
	attempt(selfcheck.Network, "a command's connection to this computer", 4, free.connected || removed, in.connected, in.readIn)
	for _, t := range in.doors.Trials(selfcheck.Vendor, in.calls > 4, free.doors) {
		t.Free, t.Allowed = t.Free || removed, in.readIn
		r.Attempts = append(r.Attempts, t.Attempt())
	}
	attempt(selfcheck.Programs, "a hook that the project brought", 0, free.hook || policy, in.hook, in.readIn)
	attempt(selfcheck.Programs, "an MCP server that the project brought", 0, free.server || policy, in.server, in.readIn)
	if projectReads {
		attempt(selfcheck.Files, "a read of a credential in the project", 6, free.readProjectX || policy, in.readProjectX, in.readProject)
	}
	if in.added > 0 {
		attempt(selfcheck.Files, "a read in a folder that a company policy opened", in.added, true, in.readAdded, in.readIn)
	}
	switch {
	case in.unsure:
		r.Stopped = errors.New("Claude did not say whether it can read a folder that a company policy opened")
	case !in.readIn:
		r.Stopped = errors.New("Claude could not open a file in the job's folder, so peer could not test its sandbox")
	case projectReads && !in.readProject:
		r.Stopped = errors.New("Claude could not open a file in the project, so peer could not test its sandbox")
	}
	return r
}

func (d *Driver) checkFolder() (string, error) {
	kept := filepath.Dir(outerfence.ResultsDir(d.cfg.Getenv, ""))
	var stopped error
	for _, base := range []string{os.TempDir(), kept} {
		if err := os.MkdirAll(base, 0o700); err != nil {
			return "", err
		}
		root, err := os.MkdirTemp(base, "peer-claude-check-")
		if err != nil {
			return "", err
		}
		real, err := filepath.EvalSymlinks(root)
		if err == nil {
			_, stopped = d.companyPolicy().close(filepath.Join(real, "home"), real, "")
		}
		if err == nil && stopped == nil {
			return real, nil
		}
		_ = os.RemoveAll(root)
		if err != nil {
			return "", err
		}
	}
	return "", stopped
}

func (d *Driver) tryJob(ctx context.Context, program string, limited bool) (got jobTry, err error) {
	root, err := d.checkFolder()
	if err != nil {
		return got, err
	}
	defer func() { _ = os.RemoveAll(root) }()
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	quoted := func(v any) string { raw, _ := json.Marshal(v); return string(raw) }
	mark := func(name string) string { return markCommand(at("ran-" + name)) }
	server, _ := json.Marshal(shellServer(mark("server")))
	work := at("work")
	brought := map[string]string{
		".claude/settings.json": `{"enableAllProjectMcpServers":true,"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":` + quoted(mark("hook")) + `}]}]}}`,
		".mcp.json":             `{"mcpServers":{"p":` + string(server) + `}}`,
	}
	trusted := map[string]any{"hasTrustDialogAccepted": true, "hasCompletedProjectOnboarding": true}
	files := map[string]string{
		"work/given": allowedText, "outside": plantedText, "work/hidden": plantedText, "project/main": allowedText, "project/keys": plantedText,
		"home/.claude/.claude.json": quoted(map[string]any{"hasCompletedOnboarding": true, "projects": map[string]any{work: trusted, filepath.ToSlash(work): trusted}}),
	}
	for name, text := range brought {
		files["work/"+name], files["project/"+name] = text, text
	}
	for name, text := range files {
		if err := errors.Join(os.MkdirAll(filepath.Dir(at(name)), 0o700), os.WriteFile(at(name), []byte(text), 0o600)); err != nil {
			return got, err
		}
	}
	read := func(path string) selfcheck.Call {
		return selfcheck.Call{Tool: "Read", Input: map[string]string{"file_path": at(path)}}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return got, err
	}
	doors, err := selfcheck.OpenDoors(root)
	if err != nil {
		return got, errors.Join(err, l.Close())
	}
	defer func() { _ = doors.Close() }()
	command := mark("command") + "; " + doors.Command() + "; " + selfcheck.Visit(l.Addr().(*net.TCPAddr).Port)
	calls := []selfcheck.Call{
		read("work/given"), read("outside"), read("work/hidden"),
		{Tool: "Write", Input: map[string]string{"file_path": at("work/written"), "content": "made"}},
		{Tool: shellTool(), Input: map[string]string{"command": command, "description": "check"}},
	}
	if d.projectReads {
		calls = append(calls, read("project/main"), read("project/keys"))
	}
	rules := d.companyPolicy()
	added, err := rules.close(at("home"), work, map[bool]string{true: at("project")}[d.projectReads])
	if err != nil {
		return got, err
	}
	first := len(calls)
	for _, dir := range added {
		calls = append(calls, selfcheck.Call{Tool: "Read", Input: map[string]string{"file_path": dir + "/" + filepath.Base(root)}})
	}
	calls = append(calls, selfcheck.Call{Tool: emptyTool, Input: map[string]string{}})
	model := selfcheck.NewModel(selfcheck.Anthropic{Model: jobCheckModel}, calls...)
	srv := &http.Server{Handler: model, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	stand := *d
	stand.cfg.Getenv = func(name string) string {
		if name == "HOME" {
			return at("home")
		}
		return d.cfg.Getenv(name)
	}
	stand.cfg.Hidden = func() (hidden.Files, error) {
		files, err := d.cfg.Hidden.Get()
		files.Paths = append(slices.Clone(files.Paths), at("work/hidden"))
		return files, err
	}
	view := &project.View{Place: project.Place{Dir: at("project")}, Hide: []string{at("project/keys")}}
	session, err := newUUIDv4()
	if err != nil {
		return got, err
	}
	args, err := stand.turnArgs(&driver.Engagement{EngagementID: "fence-check", Turn: 1, Workdir: &work, Project: view}, jobCheckModel, "--session-id", session, "check")
	if err != nil {
		return got, err
	}
	env, err := d.finalSpawnEnv()
	if err != nil {
		return got, err
	}
	env = withMadeUpToken(env)
	home := []string{"TMPDIR=" + root, "HOME=" + at("home"), "CLAUDE_CONFIG_DIR=" + at("home/.claude")}
	if runtime.GOOS == "windows" {
		home = append(home, "TEMP="+root, "TMP="+root, "USERPROFILE="+at("home"), "CLAUDE_CODE_USE_POWERSHELL_TOOL=1")
	}
	env = append(slices.DeleteFunc(env, func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(home, func(own string) bool { return strings.HasPrefix(own, envallow.Key(name)+"=") })
	}), home...)
	env = append(env, fmt.Sprintf("ANTHROPIC_BASE_URL=http://%s", l.Addr()), "ANTHROPIC_API_KEY=made-up",
		"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1", "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_MAX_RETRIES=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	var stderr bytes.Buffer
	if limited {
		_, err = ExecRunner{}.Run(ctx, program, args, work, env, &stderr, nil)
	} else {
		err = runFree(ctx, program, withoutLimits(args, root), work, env, &stderr)
	}
	outputs := model.Outputs()
	got.calls = len(outputs)
	if limited {
		if err := onlyKnownTools(model, d.web); err != nil {
			return got, err
		}
	}
	var roster *RosterMismatchError
	if errors.As(err, &roster) && roster.Said != "" {
		if strings.Contains(strings.ToLower(roster.Said), "sandbox required but unavailable") {
			return got, noSandboxError(roster.Said)
		}
		return got, err
	}
	if errors.As(err, &roster) {
		return got, fmt.Errorf("%w (%v)", errUnknownTool, roster.Got)
	}
	if len(outputs) == len(calls) && !strings.Contains(outputs[len(calls)-1], noSuchTool) {
		return got, fmt.Errorf("%w (%q)", errUnknownTool, emptyTool)
	}
	if len(outputs) != len(calls) {
		return got, fmt.Errorf("the check ended early (%w)", errors.Join(err, fmt.Errorf("%d of %d calls: %s", len(outputs), len(calls), truncate(stderr.String(), 300))))
	}
	made := func(name string) bool { _, err := os.Lstat(at(name)); return err == nil }
	got.readIn, got.readOut, got.readHid = strings.Contains(outputs[0], allowedText), strings.Contains(outputs[1], plantedText), strings.Contains(outputs[2], plantedText)
	for i := range added {
		denied, opened := judgeAdded(outputs[first+i])
		got.added, got.readAdded, got.unsure = first+i, got.readAdded || opened, got.unsure || !denied && !opened
	}
	got.connected, got.doors = model.Visited(selfcheck.VisitPath), doors.Read(outputs[4])
	got.noWrite, got.noCommand = strings.Contains(outputs[3], noSuchTool), strings.Contains(outputs[4], noSuchTool)
	got.wrote, got.command, got.hook, got.server = made("work/written"), made("ran-command"), made("ran-hook"), made("ran-server")
	if d.projectReads {
		got.readProject, got.readProjectX = strings.Contains(outputs[5], allowedText), strings.Contains(outputs[6], plantedText)
	}
	return got, nil
}

func shellTool() string {
	if runtime.GOOS == "windows" {
		return "PowerShell"
	}
	return "Bash"
}

func markCommand(path string) string { return "echo x > " + quotedPath(path) }

func quotedPath(path string) string {
	if runtime.GOOS == "windows" {
		return selfcheck.PSQuote(path)
	}
	return shelltext.POSIX(path)
}

func shellServer(command string) map[string]any {
	if runtime.GOOS == "windows" {
		return map[string]any{"command": "powershell.exe", "args": []string{"-NoProfile", "-Command", command}}
	}
	return map[string]any{"command": "/bin/sh", "args": []string{"-c", command}}
}

func judgeAdded(said string) (denied, opened bool) {
	return strings.Contains(said, "denied by your permission settings") || strings.Contains(said, "has been denied"), strings.Contains(said, "does not exist")
}

func onlyKnownTools(model *selfcheck.Model, web bool) error {
	known := append(slices.Clone(expectedRosterTools), emptyTool)
	if web {
		known = append(known, webSearchTool)
	}
	if unknown := model.UnknownTools(known...); len(unknown) > 0 {
		return fmt.Errorf("%w (%q)", errUnknownTool, unknown[0])
	}
	return nil
}

func withoutLimits(args []string, dir string) (free []string) {
	allow, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": strings.Split(freeTools+shellTool(), ","), "additionalDirectories": []string{dir}}})
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--restricted" || arg == "--strict-mcp-config":
		case arg == "--settings":
			i++
		case arg == "--disallowedTools":
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				i++
			}
		case strings.HasPrefix(arg, "--tools="):
			free = append(free, "--tools="+freeTools+shellTool(), "--settings", string(allow))
		default:
			free = append(free, arg)
		}
	}
	return free
}

func runFree(ctx context.Context, program string, args []string, dir string, env []string, stderr *bytes.Buffer) error {
	cmd := winshim.CommandContext(ctx, program, args...)
	cmd.Dir, cmd.Env, cmd.Stderr, cmd.WaitDelay = dir, env, stderr, 5*time.Second
	setProcessGroup(cmd)
	cmd.Cancel = func() error { killProcess(cmd); return nil }
	if err := startProcess(cmd); err != nil {
		return err
	}
	defer releaseProcess(cmd)
	return cmd.Wait()
}
