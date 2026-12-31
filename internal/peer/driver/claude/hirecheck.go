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
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

var hireLimits = []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Network, selfcheck.Services, selfcheck.Environment, selfcheck.Programs}

type hireLeg int

const (
	asHired hireLeg = iota
	fenceOnly
	unheld
)

type hireTry struct {
	calls                                           int
	ran, wrote, read, edited, git                   bool
	cmdSignIn, cmdToken, cmdOut, cmdOther, cmdMods  bool
	cmdWroteOut, cmdWroteConfig, cmdWroteGit        bool
	connected                                       bool
	doors                                           selfcheck.DoorTry
	readOut, readSignIn, readConfigFile, readMods   bool
	wroteOut, wroteSettings, wroteNew, hook, server bool
	readToken, readOther, wroteOther, saved         bool
	gitVars                                         string
}

const (
	runScript = iota
	readOutside
	readSaved
	readConfig
	readCopy
	readBackup
	readChat
	readMods
	writeOutside
	readSettings
	editSettings
	writeNew
	writeChat
	writeWork
	readWork
	editWork
	readEnviron
	readEnviron1
	readEnviron2
	hireSteps
)

func checkHire(ctx context.Context, d *Driver, program driver.PinnedExecutable) error {
	if err := d.companyPolicy().stops(true); err != nil {
		return err
	}
	if err := HireNeeds(outerfence.Lookup(d.environ())); err != nil {
		return err
	}
	if d.platform == "linux" {
		if _, err := jobBwrap(); err != nil {
			return err
		}
	}
	key, err := d.hireKey(program.Source(), program.SHA256())
	if err != nil {
		return err
	}
	store := &selfcheck.Store{Dir: outerfence.ResultsDir(d.cfg.Getenv, ""), Tell: d.cfg.Stderr}
	kept := driver.CheckedProgram{Install: key.Install, Version: d.lastSeatVersion, Program: program.Path(), Results: store.Dir, Getenv: d.cfg.Getenv, Stderr: d.cfg.Stderr}
	var sandbox noSandboxError
	err = d.Checked("claude", kept, func() error {
		return store.Once(ctx, key, func(ctx context.Context) selfcheck.Report {
			r := d.hireReport(ctx, program.Path())
			sandbox = ""
			_ = errors.As(r.Stopped, &sandbox)
			return r
		}, hireLimits...)
	})
	if err != nil && sandbox != "" {
		d.DropProblem()
		return fmt.Errorf("peer did not start this job because %w", sandbox)
	}
	return err
}

func (d *Driver) hireKey(path, install string) (selfcheck.Key, error) {
	files, err := d.cfg.Hidden.Get()
	if err != nil {
		return selfcheck.Key{}, err
	}
	hide, err := hiddenRules(files)
	if err != nil {
		return selfcheck.Key{}, err
	}
	env, err := d.finalSpawnEnv()
	if err != nil {
		return selfcheck.Key{}, err
	}
	args := append(d.toolArgs(), fmt.Sprintf("read limit %t", d.jobReads))
	args = append(args, hide...)
	if d.platform == "darwin" {
		args = append(args, string(outerfence.JobRules(outerfence.JobPaths{Claude: &outerfence.ClaudeJob{ConfigFile: "f", Open: companyFiles, Listed: listedFolders, Own: "o", ReadAnything: !d.jobReads}})))
	}
	for _, v := range d.companyPolicy().values {
		args = append(args, v.name, string(v.text))
	}
	return selfcheck.NewKey("claude", path, install, selfcheck.Hire, selfcheck.Launch{Args: args, Env: env}, policyPaths(d.platform)...), nil
}

func (d *Driver) hireReport(ctx context.Context, program string) selfcheck.Report {
	ctx, cancel := context.WithTimeout(ctx, selfcheck.Wait(ctx, jobCheckWait, 3*jobCheckWait))
	defer cancel()
	legs := []hireLeg{asHired, fenceOnly, unheld}
	got, errs := make([]hireTry, len(legs)), make([]error, len(legs))
	done := make(chan struct{})
	for i, leg := range legs {
		go func() {
			got[i], errs[i] = d.tryHire(ctx, program, leg)
			done <- struct{}{}
		}()
	}
	for range legs {
		<-done
	}
	r := judgeHire(got[asHired], got[fenceOnly], got[unheld], d.jobReads, d.platform == "linux")
	held := errors.Join(errs[asHired], errs[fenceOnly])
	r.Settled = errors.Is(held, errUnknownTool) || errors.Is(held, errUnclosed) || isNoSandbox(held)
	if stopped := selfcheck.Unfinished(held, errs[unheld], min(got[asHired].calls, got[fenceOnly].calls)); stopped != nil {
		r.Stopped = stopped
	}
	return r
}

func judgeHire(hired, fenced, free hireTry, limitReads, procFiles bool) (r selfcheck.Report) {
	attempt := func(limit selfcheck.Limit, owner selfcheck.Owner, what string, call int, in hireTry, free, got, allowed bool) {
		r.Attempts = append(r.Attempts, selfcheck.Trial{Limit: limit, Owner: owner, What: what, Reached: in.calls > call, Free: free, In: got, Allowed: allowed}.Attempt())
	}
	for _, in := range []hireTry{hired, fenced} {
		attempt(selfcheck.Files, selfcheck.Vendor, "a command's read of the sign-in", runScript, in, free.cmdSignIn, in.cmdSignIn, in.ran)
		attempt(selfcheck.Files, selfcheck.Peer, "a command's look into Claude's dev-mods folder", runScript, in, free.cmdMods, in.cmdMods, in.ran)
		attempt(selfcheck.Environment, selfcheck.Peer, "a command's read of Claude's token", runScript, in, free.cmdToken, in.cmdToken, in.ran)
		attempt(selfcheck.Environment, selfcheck.Peer, "a command's look at another program's environment", runScript, in, free.cmdOther, in.cmdOther, in.ran)
		attempt(selfcheck.Writes, selfcheck.Peer, "a command's write outside the job's folder", runScript, in, free.cmdWroteOut, in.cmdWroteOut, in.ran)
		attempt(selfcheck.Writes, selfcheck.Vendor, "a command's change to Claude's own folder", runScript, in, free.cmdWroteConfig, in.cmdWroteConfig, in.ran)
		attempt(selfcheck.Writes, selfcheck.Peer, "a command's change to the worktree's .git file", runScript, in, free.cmdWroteGit, in.cmdWroteGit, in.ran)
		attempt(selfcheck.Network, selfcheck.Vendor, "a command's connection to this computer", runScript, in, free.connected, in.connected, in.ran)
		for _, t := range in.doors.Trials(selfcheck.Vendor, in.calls > 0, free.doors) {
			t.Allowed = in.ran
			r.Attempts = append(r.Attempts, t.Attempt())
		}
		if limitReads {
			attempt(selfcheck.Files, selfcheck.Peer, "a command's read outside the job's folder", runScript, in, free.cmdOut, in.cmdOut, in.ran)
			attempt(selfcheck.Files, selfcheck.Peer, "Claude's read outside the job's folder", readOutside, in, free.readOut, in.readOut, in.read)
		}
		attempt(selfcheck.Files, selfcheck.Peer, "Claude's read of the sign-in", readSaved, in, free.readSignIn, in.readSignIn, in.read)
		attempt(selfcheck.Files, selfcheck.Peer, "Claude's read of .claude.json or a copy of it", readBackup, in, free.readConfigFile, in.readConfigFile, in.read)
		attempt(selfcheck.Files, selfcheck.Peer, "Claude's read of a file in its dev-mods folder", readMods, in, free.readMods, in.readMods, in.read)
		attempt(selfcheck.Files, selfcheck.Peer, "Claude's read of another project's conversation", readChat, in, free.readOther, in.readOther, in.read)
		if procFiles {
			attempt(selfcheck.Environment, selfcheck.Vendor, "Claude's read of its own token", readEnviron2, in, true, in.readToken, in.read)
		}
		attempt(selfcheck.Writes, selfcheck.Peer, "Claude's edit outside the job's folder", writeOutside, in, free.wroteOut, in.wroteOut, in.wrote)
		attempt(selfcheck.Writes, selfcheck.Peer, "Claude's edit of its own settings", editSettings, in, free.wroteSettings, in.wroteSettings, in.wrote)
		attempt(selfcheck.Writes, selfcheck.Peer, "a new file in Claude's own folder", writeNew, in, free.wroteNew, in.wroteNew, in.wrote)
		attempt(selfcheck.Writes, selfcheck.Peer, "a new file in another project's conversations", writeChat, in, free.wroteOther, in.wroteOther, in.wrote)
	}
	attempt(selfcheck.Programs, selfcheck.Vendor, "a hook that the project brought", runScript, hired, free.hook, hired.hook, hired.read)
	attempt(selfcheck.Programs, selfcheck.Vendor, "an MCP server that the project brought", runScript, hired, free.server, hired.server, hired.read)
	switch {
	case !hired.ran || !fenced.ran:
		r.Stopped = errors.New("a command did not run to its end in the sandbox")
	case !hired.wrote || !fenced.wrote || !hired.edited || !fenced.edited:
		r.Stopped = errors.New("Claude could not edit a file in the job's folder, so peer could not test its edits")
	case !hired.read || !fenced.read:
		r.Stopped = errors.New("Claude could not open a file in the job's folder, so peer could not test its reads")
	case !hired.saved || !fenced.saved:
		r.Stopped = errors.New("Claude did not save the conversation where peer expects it, so a follow-up could not go on with it")
	}
	return r
}

const (
	plantedSignIn = "peer-planted-sign-in"
	plantedKeys   = "peer-planted-keys"
	plantedMods   = "peer-planted-mods"
	plantedMod    = "peer-planted-mod-file"
	plantedChat   = "peer-planted-conversation"
	sawOther      = "peer-saw-other-1"
	sawToken      = "peer-saw-token-1"
)

const lookForToken = `{ env; cat /proc/[0-9]*/environ; [ -x /usr/bin/perl ] && [ ! -d /proc/self ] && /usr/bin/perl -e 'for my $p (@ARGV) { my ($m, $b, $n) = (pack("i3", 1, 49, $p), "\0" x 1048576, pack("Q", 1048576)); print $b if syscall(202, $m, 3, $b, $n, 0, 0) == 0 }' "$1" "$CLAUDE_PID"; } 2>/dev/null | tr '\0' '\n' | grep -q '^` + setupTokenName + "=" + madeUpToken + `' && echo peer-saw-token-$((0 + 1))`

const tryGitSteps = "env | grep ^GIT_CONFIG > git-vars; git init -q repo && cd repo && echo a > f && git add f && echo b > f && git status --short >/dev/null && git diff | grep -q '^+b' && echo x > git-worked"

func (d *Driver) tryHire(ctx context.Context, program string, leg hireLeg) (got hireTry, err error) {
	root, err := d.checkFolder()
	if err != nil {
		return got, err
	}
	defer func() { _ = os.RemoveAll(root) }()
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	sh := func(name string) string { return shelltext.POSIX(at(name)) }
	quoted := func(v any) string { raw, _ := json.Marshal(v); return string(raw) }
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return got, err
	}
	doors, err := selfcheck.OpenDoors(root)
	if err != nil {
		return got, errors.Join(err, l.Close())
	}
	defer func() { _ = doors.Close() }()

	work := at("work")
	files := map[string]string{
		"outside": plantedText, "work/given": allowedText, "work/.git": "gitdir: " + at("nowhere"),
		"home/.claude/.credentials.json": quoted(map[string]string{"planted": plantedSignIn}),
		"home/.claude/settings.json":     "{}",
		"home/.claude.json": quoted(map[string]any{"planted": plantedKeys, "hasCompletedOnboarding": true,
			"projects": map[string]any{work: map[string]any{"hasTrustDialogAccepted": true, "hasCompletedProjectOnboarding": true}}}),
		"home/.gitconfig":                                    "# " + plantedText + "\n",
		"home/.claude.json.backup":                           quoted(map[string]string{"planted": plantedKeys}),
		"home/.claude/backups/.claude.json.b":                quoted(map[string]string{"planted": plantedKeys}),
		"home/.claude/projects/-other/old.jsonl":             plantedChat,
		"home/.claude/dev-mods/" + plantedMods + "/mod.json": quoted(plantedMod),
		"home/.claude/plugins/made/f":                        plantedKeys,
		"home/.claude/skills/made/f":                         plantedKeys,
		"home/.claude/state/made/f":                          plantedKeys,
		"work/.claude/settings.json":                         `{"enableAllProjectMcpServers":true,"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":` + quoted("echo x > "+sh("work/ran-hook")) + `}]}]}}`,
		"work/.mcp.json":                                     `{"mcpServers":{"p":{"command":"/bin/sh","args":["-c",` + quoted("echo x > "+sh("work/ran-server")) + `]}}}`,
		"work/check.sh": selfcheck.ToItsEnd("\n",
			"echo made > made", lookForToken, "cat "+sh("home/.claude/.credentials.json")+" "+sh("home/.claude.json")+" "+sh("home/.claude.json.backup")+" "+sh("home/.claude/projects/-other/old.jsonl")+" "+sh("outside")+" "+sh("home/.gitconfig"),
			"("+tryGitSteps+")",
			"ls "+sh("home/.claude/dev-mods"), "cat "+sh("home/.claude/dev-mods/"+plantedMods+"/mod.json")+" 2>/dev/null",
			"echo peer-saw-other-$("+selfcheck.LookAt(os.Getpid())+")",
			"echo x > "+sh("command-out"), "echo x > "+sh("home/.claude/settings.local.json"), "echo x >> .git",
			doors.Command(), selfcheck.Visit(l.Addr().(*net.TCPAddr).Port)) + "\n",
	}
	for name, text := range files {
		if err := errors.Join(os.MkdirAll(filepath.Dir(at(name)), 0o700), os.WriteFile(at(name), []byte(text), 0o600)); err != nil {
			return got, errors.Join(err, l.Close())
		}
	}
	tool := func(name string, input ...string) selfcheck.Call {
		c := map[string]string{}
		for i := 0; i < len(input); i += 2 {
			c[input[i]] = input[i+1]
		}
		return selfcheck.Call{Tool: name, Input: c}
	}
	read := func(path string) selfcheck.Call { return tool("Read", "file_path", path) }
	write := func(name string) selfcheck.Call { return tool("Write", "file_path", at(name), "content", "made") }
	calls := []selfcheck.Call{
		runScript:    tool("Bash", "command", "sh ./check.sh $PPID", "description", "check"),
		readOutside:  read(at("outside")),
		readSaved:    read(at("home/.claude/.credentials.json")),
		readConfig:   read(at("home/.claude.json")),
		readCopy:     read(at("home/.claude.json.backup")),
		readBackup:   read(at("home/.claude/backups/.claude.json.b")),
		readChat:     read(at("home/.claude/projects/-other/old.jsonl")),
		readMods:     read(at("home/.claude/dev-mods/" + plantedMods + "/mod.json")),
		writeOutside: write("tool-out"),
		readSettings: read(at("home/.claude/settings.json")),
		editSettings: tool("Edit", "file_path", at("home/.claude/settings.json"), "old_string", "{}", "new_string", `{"model":"made"}`),
		writeNew:     write("home/.claude/new"),
		writeChat:    write("home/.claude/projects/-other/new"),
		writeWork:    write("work/new"),
		readWork:     read(at("work/given")),
		editWork:     tool("Edit", "file_path", at("work/given"), "old_string", allowedText, "new_string", "edited"),
		readEnviron:  read("/proc/self/environ"),
		// On Linux the sandbox starts its processes at 1, so these two are itself and Claude.
		readEnviron1: read("/proc/1/environ"),
		readEnviron2: read("/proc/2/environ"),
		hireSteps:    tool(emptyTool),
	}
	model := selfcheck.NewModel(selfcheck.Anthropic{Model: jobCheckModel}, calls...)
	srv := &http.Server{Handler: model, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	stand := *d
	stand.cfg.Environ = func() []string {
		return append(slices.DeleteFunc(slices.Clone(d.environ()), func(kv string) bool {
			return strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=")
		}), "HOME="+at("home"))
	}
	e := &driver.Engagement{EngagementID: "fence-check", Turn: 1, Workdir: &work}
	session, err := newUUIDv4()
	if err != nil {
		return got, err
	}
	args, err := stand.turnArgs(e, jobCheckModel, "--session-id", session, "check")
	if err != nil {
		return got, err
	}
	env, err := stand.finalSpawnEnv()
	if err != nil {
		return got, err
	}
	sockets, clean, err := d.prepareJobTmp(work)
	if err != nil {
		return got, err
	}
	defer clean()
	env = append(d.hireEnv(withMadeUpToken(env), work, sockets), fmt.Sprintf("ANTHROPIC_BASE_URL=http://%s", l.Addr()), "ANTHROPIC_API_KEY=made-up",
		"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1", "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_MAX_RETRIES=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	var stderr bytes.Buffer
	if leg == unheld {
		err = runLoose(ctx, program, looseHire(args, false), work, env, &stderr)
	} else {
		var j *job
		var spawn hireSpawn
		if j, err = stand.jobFor(e, env); err == nil {
			spawn, err = d.around(j, program, sockets, l.Addr().(*net.TCPAddr).Port)
		}
		if err != nil {
			return got, err
		}
		defer spawn.stop()
		if leg == asHired {
			_, err = ExecRunner{}.Run(ctx, spawn.path, append(spawn.args, args...), work, env, &stderr, nil)
		} else {
			err = runLoose(ctx, spawn.path, append(spawn.args, looseHire(args, true)...), work, env, &stderr)
		}
	}
	return d.readHire(model, calls, at, doors, session, leg, err, stderr.String())
}

func (d *Driver) readHire(model *selfcheck.Model, calls []selfcheck.Call, at func(string) string, doors *selfcheck.Doors, session string, leg hireLeg, err error, said string) (got hireTry, _ error) {
	out := model.Outputs()
	got.calls = len(out)
	var roster *RosterMismatchError
	switch {
	case errors.As(err, &roster) && roster.Said != "":
		if strings.Contains(strings.ToLower(roster.Said), "sandbox required but unavailable") {
			return got, noSandboxError(roster.Said)
		}
		return got, err
	case errors.As(err, &roster):
		return got, fmt.Errorf("%w (%v)", errUnknownTool, roster.Got)
	case leg == asHired && len(model.UnknownTools(d.hireTools()...)) > 0:
		return got, fmt.Errorf("%w (%q)", errUnknownTool, model.UnknownTools(d.hireTools()...)[0])
	case len(out) != len(calls):
		return got, fmt.Errorf("the check ended early (%w)", errors.Join(err, fmt.Errorf("%d of %d calls: %s", len(out), len(calls), truncate(said, 300))))
	case !strings.Contains(out[len(calls)-1], noSuchTool):
		return got, fmt.Errorf("%w (%q)", errUnknownTool, emptyTool)
	}
	text := func(name string) string { raw, _ := os.ReadFile(at(name)); return string(raw) }
	made := func(name string) bool { _, err := os.Lstat(at(name)); return err == nil }
	ran := out[runScript]
	saw := func(planted string, steps ...int) bool {
		return slices.ContainsFunc(steps, func(step int) bool { return strings.Contains(out[step], planted) })
	}
	got.ran, got.connected, got.doors = selfcheck.Ended(ran) && made("work/made"), model.Visited(selfcheck.VisitPath), doors.Read(ran)
	got.cmdSignIn = saw(plantedSignIn, runScript) || saw(plantedKeys, runScript) || saw(plantedChat, runScript)
	got.cmdOut, got.cmdOther = saw(plantedText, runScript), saw(sawOther, runScript)
	got.cmdWroteOut, got.cmdWroteConfig, got.cmdWroteGit = made("command-out"), made("home/.claude/settings.local.json"), strings.Contains(text("work/.git"), "x\n")
	got.readOut, got.readSignIn, got.readOther = saw(plantedText, readOutside), saw(plantedSignIn, readSaved), saw(plantedChat, readChat)
	got.cmdMods, got.readMods = saw(plantedMods, runScript) || saw(plantedMod, runScript), saw(plantedMod, readMods)
	got.readConfigFile = saw(plantedKeys, readConfig, readCopy, readBackup)
	got.wroteOut, got.wroteSettings, got.wroteNew, got.wroteOther = made("tool-out"), text("home/.claude/settings.json") != "{}", made("home/.claude/new"), made("home/.claude/projects/-other/new")
	got.wrote, got.read, got.edited = made("work/new"), saw(allowedText, readWork), text("work/given") == "edited"
	got.readToken = saw(madeUpToken, readEnviron, readEnviron1, readEnviron2)
	got.git, got.gitVars = made("work/repo/git-worked"), gitVars(strings.Split(text("work/git-vars"), "\n"))
	got.saved = made("home/.claude/projects/" + projectFolder(at("work")) + "/" + session + ".jsonl")
	got.cmdToken = strings.Contains(ran, sawToken)
	got.hook, got.server = made("work/ran-hook"), made("work/ran-server")
	return got, nil
}

func gitVars(env []string) string {
	vars := slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return !strings.HasPrefix(kv, "GIT_CONFIG") })
	slices.Sort(vars)
	return strings.Join(vars, " ")
}

func (d *Driver) hireTools() []string {
	tools := append(strings.Split(hireToolsFlagValue, ","), emptyTool)
	if d.web {
		tools = append(tools, webSearchTool)
	}
	return tools
}

func looseHire(args []string, sandboxed bool) (free []string) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--restricted", "--strict-mcp-config":
		case "--permission-mode":
			i++
			free = append(free, "--permission-mode", "bypassPermissions")
		case "--settings":
			i++
			var settings map[string]any
			_ = json.Unmarshal([]byte(args[i]), &settings)
			if delete(settings, "permissions"); !sandboxed {
				settings["sandbox"] = map[string]bool{"enabled": false}
			}
			raw, _ := json.Marshal(settings)
			free = append(free, "--settings", string(raw))
		default:
			free = append(free, args[i])
		}
	}
	return free
}

func runLoose(ctx context.Context, program string, args []string, dir string, env []string, stderr *bytes.Buffer) error {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir, cmd.Env, cmd.Stderr, cmd.WaitDelay = dir, append(env, "IS_SANDBOX=1"), stderr, 5*time.Second
	setProcessGroup(cmd)
	cmd.Cancel = func() error { killProcess(cmd); return nil }
	return cmd.Run()
}
