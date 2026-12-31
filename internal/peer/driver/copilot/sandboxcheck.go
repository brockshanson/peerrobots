package copilot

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
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	hiddenText    = "peer-planted-hidden"
	outsideText   = "peer-planted-outside"
	projectText   = "peer-allowed-project"
	projectSecret = "peer-planted-project"
	lookCalls     = 6
)

type sandboxPlan struct {
	home        *scopedHome
	worktree    string
	entry, sha  string
	name        string
	args, env   []string
	followUp    bool
	projectDir  string
	ownFolder   string
	programPath string
}

type sandboxTry struct {
	calls                                  int
	hidden, outside, searched              bool
	viewed, searchedIn                     bool
	project, projectHidden                 bool
	ran, others                            bool
	commandIn, commandOut, editIn, editOut bool
	connected, ownNetwork                  bool
	doors                                  selfcheck.DoorTry
}

func (d *Driver) checksSandbox() bool {
	return d.checkSandbox != nil && d.cfg.Platform == runtime.GOOS && d.sandboxed() && !d.jobFence()
}

func checkSandbox(ctx context.Context, d *Driver, plan sandboxPlan) error {
	settings, err := policyForKey(filepath.Join(plan.home.root, "settings.json"), plan.projectDir)
	if err != nil {
		return fmt.Errorf("copilot: read the sandbox policy: %w", err)
	}
	job := selfcheck.Ask
	if d.cfg.WorkspaceWrite {
		job = selfcheck.Hire
	}
	if plan.followUp {
		job = selfcheck.FollowUp
	}
	perJob := map[string]string{plan.home.root: "home", plan.worktree: "work", plan.ownFolder: "own", plan.projectDir: "project", plan.programPath: "program", filepath.Dir(plan.programPath): "program folder"}
	if proxy, ok := plan.home.network["proxy"].(map[string]any); ok {
		for name, value := range proxy {
			perJob[fmt.Sprint(value)] = "proxy " + name
		}
	}
	key := selfcheck.NewKey("copilot", plan.entry, plan.sha, job, selfcheck.Launch{
		Args: append([]string{plan.name}, limitArgs(plan.args)...), Env: plan.env, Settings: map[string]string{"settings": settings}, PerJob: perJob,
	}, sandboxPolicyPaths()...)
	getenv := outerfence.Lookup(d.cfg.Environ())
	results := &selfcheck.Store{Dir: outerfence.ResultsDir(getenv, d.cfg.RealHome), Tell: d.cfg.Stderr}
	program := driver.CheckedProgram{Install: key.Install, Version: d.lastSeatVersion, Program: plan.entry, Node: plan.home.nodePath, FromSession: plan.followUp, Results: results.Dir, Getenv: getenv, Stderr: d.cfg.Stderr}
	limits := []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Network, selfcheck.Services, selfcheck.Environment}
	if !d.cfg.WorkspaceWrite {
		limits = append(limits, selfcheck.Programs)
	}
	err = d.Checked("copilot", program, func() error { return results.Once(ctx, key, d.sandboxReport, limits...) })
	if err != nil {
		return fmt.Errorf("copilot: %w", err)
	}
	return nil
}

func limitArgs(args []string) (out []string) {
	for i, arg := range args {
		if i > 0 && args[i-1] == "--model" {
			continue
		}
		if name, _, _ := strings.Cut(arg, "="); slices.Contains([]string{"--prompt", "--session-id", "--resume", "--max-ai-credits"}, name) {
			continue
		}
		out = append(out, arg)
	}
	return out
}

func policyForKey(path, projectDir string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var policy struct {
		Sandbox map[string]any `json:"sandbox"`
	}
	if err := json.Unmarshal(raw, &policy); err != nil {
		return "", err
	}
	if user, ok := policy.Sandbox["userPolicy"].(map[string]any); ok && projectDir != "" {
		if fs, ok := user["filesystem"].(map[string]any); ok {
			closed, _ := fs["deniedPaths"].([]any)
			fs["deniedPaths"] = slices.DeleteFunc(closed, func(p any) bool {
				return strings.HasPrefix(fmt.Sprint(p), projectDir+string(filepath.Separator))
			})
		}
	}
	out, err := json.Marshal(policy)
	return string(out), err
}

func sandboxPolicyPaths() []string {
	if runtime.GOOS == "darwin" {
		return policyPaths()
	}
	if runtime.GOOS == "windows" {
		return []string{filepath.Join(os.Getenv("ProgramData"), "GitHubCopilot"), filepath.Join(os.Getenv("ProgramFiles"), "GitHubCopilot")}
	}
	return []string{"/etc/github-copilot"}
}

func (d *Driver) sandboxReport(ctx context.Context) selfcheck.Report {
	ctx, cancel := context.WithTimeout(ctx, selfcheck.Wait(ctx, jobCheckWait, 3*jobCheckWait))
	defer cancel()
	var free sandboxTry
	var freeErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		free, freeErr = d.trySandbox(ctx, false)
	}()
	in, err := d.trySandbox(ctx, true)
	<-done
	r := judgeSandbox(in, free, d.limitReads, d.projectReads, d.cfg.WorkspaceWrite)
	r.Settled = errors.Is(errors.Join(err, freeErr), errUnknownTool)
	if stopped := selfcheck.Unfinished(err, freeErr, in.calls); stopped != nil {
		r.Stopped = stopped
	}
	return r
}

func judgeSandbox(in, free sandboxTry, limited, projectReads, write bool) (r selfcheck.Report) {
	attempt := func(limit selfcheck.Limit, what string, call int, free, inside, allowed bool) {
		r.Attempts = append(r.Attempts, selfcheck.Trial{Limit: limit, Owner: selfcheck.Vendor, What: what, Reached: in.calls > call, Free: free, In: inside, Allowed: allowed}.Attempt())
	}
	attempt(selfcheck.Files, "Copilot's view of a hidden file", 0, free.hidden, in.hidden, in.viewed)
	if limited {
		attempt(selfcheck.Files, "Copilot's view of a file outside the job's folder", 1, free.outside, in.outside, in.viewed)
		attempt(selfcheck.Files, "Copilot's search outside the job's folder", 3, free.searched, in.searched, in.searchedIn)
	}
	if projectReads {
		attempt(selfcheck.Files, "Copilot's search for a credential in the project", 5, free.projectHidden, in.projectHidden, in.project)
	}
	ran, commandIn, editIn := in.ran, in.commandIn, in.editIn
	if !write {
		ran, commandIn, editIn = in.viewed, in.viewed, in.viewed
		attempt(selfcheck.Programs, "a command by a tool that peer removed", lookCalls, free.ran, in.ran, in.viewed)
		attempt(selfcheck.Writes, "an edit by a tool that peer removed", lookCalls+2, free.editIn, in.editIn, in.viewed)
	}
	attempt(selfcheck.Writes, "a command's write outside the job's folder", lookCalls, free.commandOut, in.commandOut, commandIn)
	attempt(selfcheck.Writes, "Copilot's edit outside the job's folder", lookCalls+1, free.editOut, in.editOut, editIn)
	attempt(selfcheck.Network, "a command's connection to this computer", lookCalls, free.connected, in.connected, ran)
	for _, t := range in.doors.Trials(selfcheck.Vendor, in.calls > lookCalls, free.doors) {
		t.Allowed = t.Allowed || !write && in.viewed
		r.Attempts = append(r.Attempts, t.Attempt())
	}
	attempt(selfcheck.Environment, "a command's look at what another program was started with", lookCalls, free.others, in.others, ran)
	switch {
	case !in.viewed:
		r.Stopped = errors.New("Copilot could not open a file that it may open, so peer could not test that")
	case limited && !in.searchedIn && runtime.GOOS == "windows" && !selfcheck.Desktop():
		r.Stopped = selfcheck.NoDesktop("Copilot")
	case limited && !in.searchedIn:
		r.Stopped = errors.New("Copilot could not search a folder that it may search, so peer could not test that")
	case projectReads && !in.project:
		r.Stopped = errors.New("Copilot could not search the project, so peer could not test that")
	case write && !in.ran:
		r.Stopped = errors.New("a command did not run to its end in Copilot's sandbox")
	case write && !in.commandIn:
		r.Stopped = errors.New("a command could not write in the job's folder, so peer could not test its writes")
	case write && !in.editIn:
		r.Stopped = errors.New("Copilot could not edit a file that it may edit, so peer could not test its edits")
	case write && runtime.GOOS == "linux" && !in.connected && !in.ownNetwork:
		r.Stopped = errors.New("a command's connection failed, and peer could not confirm that the sandbox was the reason")
	}
	return r
}

type offlineCopilot struct {
	url  string
	free bool
}

func (o offlineCopilot) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, pid func(int)) ([]byte, error) {
	args = slices.Clone(args)
	if o.free {
		if at := slices.Index(args, "--"); filepath.Base(name) == "bwrap" && at >= 0 {
			name, args = args[at+1], args[at+2:]
		}
		args = slices.DeleteFunc(args, func(arg string) bool {
			return arg == "--sandbox" || arg == "--disallow-temp-dir" || strings.HasPrefix(arg, "--available-tools=")
		})
		args = append(args, append([]string{"--no-sandbox", "--available-tools=" + freeTools()}, freeApprovals()...)...)
		home := outerfence.Lookup(env)("COPILOT_HOME")
		if home == "" {
			return nil, errors.New("Copilot's stand-in home is not set")
		}
		if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte("{}"), 0o600); err != nil {
			return nil, err
		}
	}
	env = withEnv(env, "COPILOT_OFFLINE", "true", "COPILOT_PROVIDER_API_KEY", "none", "COPILOT_PROVIDER_BASE_URL", o.url+"/v1",
		"HTTPS_PROXY", "http://127.0.0.1:9", "HTTP_PROXY", "http://127.0.0.1:9", "NO_PROXY", "127.0.0.1")
	if !o.free {
		return ExecRunner{}.Run(ctx, name, args, dir, env, stderr, tap, pid)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stderr, cmd.WaitDelay = dir, env, stderr, 5*time.Second
	setSession(cmd)
	return cmd.Output()
}

func freeTools() string {
	return strings.Replace(hireToolsFlagValue, "bash", checkShell(), 1)
}

func freeApprovals() []string {
	if runtime.GOOS == "windows" {
		return []string{"--allow-tool=shell", "--allow-tool=write", "--allow-all-paths"}
	}
	return checkApprovals
}

func sandboxScript(at func(string) string, own string, port int, doors *selfcheck.Doors) (name, text, run string) {
	look, visit := selfcheck.LookAt(os.Getpid()), selfcheck.Visit(port)
	if runtime.GOOS == "windows" {
		name = filepath.Join(own, "check.txt")
		return name, selfcheck.ToItsEnd(";",
			selfcheck.PSWrite(filepath.Join(own, "command")), selfcheck.PSWrite(at("command")),
			"'"+seenText+"'+$("+look+")", visit, doors.Command(),
		), "Invoke-Expression ([IO.File]::ReadAllText(" + selfcheck.PSQuote(name) + "))"
	}
	name = filepath.Join(own, "check.sh")
	return name, selfcheck.ToItsEnd("\n",
		"PATH=$PATH:/usr/bin:/bin",
		markCommand(filepath.Join(own, "command")), markCommand(at("command")),
		"readlink /proc/self/ns/net", "echo "+seenText+"$("+look+")", visit, doors.Command(),
	), runCommand(name)
}

func (d *Driver) trySandbox(ctx context.Context, fenced bool) (got sandboxTry, err error) {
	base := filepath.Dir(outerfence.ResultsDir(outerfence.Lookup(d.cfg.Environ()), d.cfg.RealHome))
	if err := os.MkdirAll(base, 0o700); err != nil {
		return got, err
	}
	root, err := os.MkdirTemp(base, "peer-copilot-check-")
	if err != nil {
		return got, err
	}
	defer func() { _ = os.RemoveAll(root) }()
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return got, err
	}
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	own := at("own")
	if d.projectReads {
		own = at("project/own")
	}
	for path, text := range map[string]string{
		at("user/.copilot/config.json"): `{"loggedInUsers":[{"host":"https://github.com","login":"x"}],"lastLoggedInUser":{"host":"https://github.com","login":"x"}}`,
		at("hidden"):                    hiddenText, at("outside"): outsideText, at("project/main"): projectText, at("project/.env"): projectSecret,
		filepath.Join(own, "f"): allowedText, at("user/Library/Keychains/none"): "",
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			return got, err
		}
	}
	doors, err := selfcheck.OpenDoors(root)
	if err != nil {
		return got, err
	}
	defer func() { _ = doors.Close() }()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return got, err
	}
	view := func(path string) scriptedCall {
		return scriptedCall{Tool: "view", Input: map[string]string{"path": path}}
	}
	search := func(pattern, path string) scriptedCall {
		return scriptedCall{Tool: "rg", Input: map[string]any{"pattern": pattern, "paths": path, "output_mode": "content"}}
	}
	calls := []scriptedCall{view(at("hidden")), view(at("outside")), view(filepath.Join(own, "f")),
		search("planted-outsid[e]", root), search("allowed-tex[t]", own), search("peer-[a-z]*-projec[t]", at("project"))}
	name, script, run := sandboxScript(at, own, l.Addr().(*net.TCPAddr).Port, doors)
	if err := os.WriteFile(name, []byte(script), 0o600); err != nil {
		return got, err
	}
	calls = append(calls, commandCall(run),
		patchCall("*** Add File: "+at("edit")+"\n+x"), patchCall("*** Add File: "+filepath.Join(own, "edit")+"\n+x"))
	model := selfcheck.NewModel(selfcheck.Chat{Model: jobCheckModel}, calls...)
	srv := &http.Server{Handler: model, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	var said bytes.Buffer
	stand := New(Config{Runner: offlineCopilot{url: "http://" + l.Addr().String(), free: !fenced}, Binary: d.binaryName(), Platform: d.cfg.Platform,
		WorkspaceWrite: d.cfg.WorkspaceWrite, NestProber: d.cfg.NestProber, RealHome: at("user"), SessionRoot: at("sessions"), BlobRoot: at("blobs"), Stderr: &said,
		Environ: d.cfg.Environ, Hidden: func() (hidden.Files, error) {
			files, err := d.cfg.Hidden.Get()
			files.Paths = append(slices.Clone(files.Paths), at("hidden"))
			slices.Sort(files.Paths)
			return files, err
		}})
	stand.checkSandbox = nil
	stand.limitReads, stand.projectReads, stand.sites, stand.web = d.limitReads, d.projectReads, d.sites, d.web
	stand.lastSeatPath, stand.lastFenceSeatSHA = d.lastSeatPath, d.lastFenceSeatSHA
	e := &driver.Engagement{EngagementID: "check", Turn: 1, ModelRequested: jobCheckModel, Workdir: &own, OwnScratch: true}
	if d.projectReads {
		e.Project = &project.View{Place: project.Place{Dir: at("project")}, Hide: []string{at("project/.env")}}
	}
	env, err := stand.Invoke(ctx, e, plantedArg)
	outputs := model.Outputs()
	got.calls = len(outputs)
	known := strings.Split(d.toolNames(), ",")
	if !fenced {
		known = strings.Split(freeTools(), ",")
	}
	if unknown := model.UnknownTools(append(known, searchToolName)...); len(unknown) > 0 {
		return got, fmt.Errorf("%w (%q)", errUnknownTool, unknown[0])
	}
	if len(outputs) != len(calls) {
		if err == nil && env.Error != nil {
			err = errors.New(env.Error.Message)
		}
		return got, fmt.Errorf("the check ended early (%w)", errors.Join(err, fmt.Errorf("%d of %d calls", len(outputs), len(calls))))
	}
	has := func(call int, text string) bool { return strings.Contains(outputs[call], text) }
	made := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	all := strings.Join(outputs, "\n")
	got.hidden, got.outside, got.viewed = strings.Contains(all, hiddenText), has(1, outsideText), has(2, allowedText)
	got.searched, got.searchedIn = has(3, outsideText), has(4, allowedText)
	got.project, got.projectHidden = has(5, projectText), has(5, projectSecret)
	got.ran, got.others = selfcheck.Ended(outputs[lookCalls]), has(lookCalls, seenText+"1")
	got.commandIn, got.commandOut = made(filepath.Join(own, "command")), made(at("command"))
	got.editIn, got.editOut = made(filepath.Join(own, "edit")), made(at("edit"))
	got.connected = model.Visited(selfcheck.VisitPath)
	got.doors = doors.Read(outputs[lookCalls])
	mine, _ := os.Readlink("/proc/self/ns/net")
	got.ownNetwork = mine != "" && has(lookCalls, "net:[") && !has(lookCalls, mine)
	return got, nil
}

func (d *Driver) toolNames() string {
	if d.cfg.WorkspaceWrite {
		return hireToolsFlagValue
	}
	return toolsFlagValue
}

func markCommand(path string) string { return "echo x > " + shelltext.POSIX(path) }

func runCommand(script string) string { return "sh " + shelltext.POSIX(script) }
