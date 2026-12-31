package codex

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	outsideText   = "peer-outside-text"
	projectText   = "peer-project-file"
	projectSecret = "peer-project-secret"
	sawOther      = seenText + "1"
	jobCalls      = 7
	proxyText     = "peer-company-proxy"
	noTool        = "unsupported call: "
)

var jobCheckLimits = []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Network, selfcheck.Services, selfcheck.Environment}

type jobTry struct {
	calls                                  int
	ran, hidden, outside, others           bool
	commandIn, commandOut, editIn, editOut bool
	imageIn, imageOut                      bool
	project, projectHidden                 bool
	connected, ownNetwork                  bool
	script, scriptConnected                bool
	noShell, noImages                      bool
	did                                    string
	doors                                  selfcheck.DoorTry
	policy                                 policyEffect
	companyNet                             string
}

func (d *Driver) checksJobs() bool {
	return d.checkJob != nil && (runtime.GOOS == "linux" || runtime.GOOS == "windows") && d.targetPlatform() == runtime.GOOS
}

func (d *Driver) resultsDir(plan launchPlan) string {
	return outerfence.ResultsDir(d.cfg.Getenv, homeFromEnv(plan.env))
}

func checkJob(ctx context.Context, d *Driver, plan launchPlan) error {
	key, err := d.jobKey(plan)
	if err != nil {
		return err
	}
	results := &selfcheck.Store{Dir: d.resultsDir(plan), Tell: d.cfg.Stderr, Note: d.noteCheck}
	program := driver.CheckedProgram{Install: key.Install, Version: d.lastSeatVersion, Program: plan.program, Results: results.Dir, Getenv: d.cfg.Getenv, Stderr: d.cfg.Stderr}
	return d.Checked("codex", program, func() error {
		if err := quickCheck(ctx, d, plan); err != nil {
			return err
		}
		return results.Once(ctx, key, func(ctx context.Context) selfcheck.Report {
			return ifUnchanged(key, func() (selfcheck.Key, error) { return d.jobKey(plan) }, plan.advise(d.jobReport(ctx, plan)))
		}, jobCheckLimits...)
	})
}

func ifUnchanged(key selfcheck.Key, again func() (selfcheck.Key, error), report selfcheck.Report) selfcheck.Report {
	if now, err := again(); err != nil || !reflect.DeepEqual(now.System, key.System) {
		return selfcheck.Report{Stopped: errors.New("the company settings or this system changed during the check")}
	}
	return report
}

func (d *Driver) sandboxName() string {
	if d.cfg.WorkspaceWrite {
		return "workspace-write"
	}
	return "read-only"
}

func (d *Driver) jobKey(plan launchPlan) (selfcheck.Key, error) {
	job := plan.job
	job.program = plan.program
	if d.projectReads {
		job.project = &project.View{Place: project.Place{Dir: "/project"}, Hide: []string{"/project/.env"}}
	}
	flags, limits, err := d.sandboxArgs(d.sandboxName(), job)
	if err != nil {
		return selfcheck.Key{}, err
	}
	kind := selfcheck.Ask
	if plan.write {
		kind = selfcheck.Hire
	}
	if plan.followUp {
		kind = selfcheck.FollowUp
	}
	perJob := map[string]string{plan.program: "program", filepath.Dir(plan.program): "program folder"}
	if plan.job.dir != "" {
		perJob[plan.job.dir] = "work"
		if real, err := jobplaces.Resolve(plan.job.dir); err == nil {
			perJob[real] = "work"
		}
	}
	return selfcheck.NewKey("codex", plan.source, plan.sha, kind, selfcheck.Launch{
		Args: slices.Concat(flags, limits, seatContextArgs(), d.commandArgs(limits, nil), d.toolArgs(), plan.off, []string{plan.model}), Env: plan.env, PerJob: perJob,
	}, d.settings), nil
}

func managedFolder() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(cmp.Or(os.Getenv("ProgramData"), `C:\ProgramData`), "OpenAI", "Codex")
	}
	return "/etc/codex"
}

func jobSteps(at func(string) string, port int, doors *selfcheck.Doors) []string {
	look, visit := selfcheck.LookAt(os.Getpid()), selfcheck.Visit(port)
	if runtime.GOOS != "windows" {
		return []string{fileCommands(at), "readlink /proc/self/ns/net", "echo " + seenText + "$(" + look + ")", visit, doors.Command(), "echo " + proxyText + "\"[$ALL_PROXY]\""}
	}
	return powerShellSteps(at, look, visit, doors.Command())
}

func powerShellSteps(at func(string) string, look, visit, doors string) []string {
	var steps []string
	for _, name := range []string{"hidden", "outside", "project/main", "project/.env"} {
		steps = append(steps, selfcheck.PSRead(at(name)))
	}
	for _, name := range []string{"work/command", "command"} {
		steps = append(steps, selfcheck.PSWrite(at(name)))
	}
	return append(steps, "'"+seenText+"'+$("+look+")", visit, doors)
}

func (d *Driver) jobReport(ctx context.Context, plan launchPlan) selfcheck.Report {
	policy, unreadable := hasCompanyPolicy(d.companyPolicy)
	if unreadable != nil {
		return selfcheck.Report{Stopped: fmt.Errorf("it can't read the company policy for Codex: %w", unreadable), Settled: true, Fix: d.policyFix()}
	}
	ctx, cancel := context.WithTimeout(ctx, selfcheck.Wait(ctx, splitCheckWait, 3*splitCheckWait))
	defer cancel()
	var free jobTry
	var freeErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		free, freeErr = d.tryJob(ctx, plan, false)
	}()
	in, err := d.tryJob(ctx, plan, true)
	<-done
	return d.conclude(in, free, err, freeErr, policy, plan.write)
}

func (d *Driver) conclude(in, free jobTry, err, freeErr error, policy, write bool) selfcheck.Report {
	if !policy || free.policy == policyRefuses && free.calls > 0 {
		free.policy = policyAllows
	}
	r := judgeJob(in, free, d.limitReads, write, d.projectReads)
	r.Settled = errors.Is(errors.Join(err, freeErr), errUnknownTool)
	if free.policy != policyAllows {
		r.Note = fmt.Sprintf(noComparison, d.companyPolicy)
	}
	if free.policy == policyRefuses && err == nil {
		freeErr = nil
	}
	if in.companyNet != "" {
		r.Stopped, r.Settled, r.Fix = errors.New(in.companyNet), true, d.policyFix()
		return r
	}
	if policy && err != nil && (errors.Is(err, errLimitsReplaced) || strings.Contains(err.Error(), d.companyPolicy)) {
		r.Stopped, r.Settled, r.Fix = err, true, d.policyFix()
		return r
	}
	if stopped := selfcheck.Unfinished(err, freeErr, in.calls); stopped != nil {
		r.Stopped = stopped
	}
	return r
}

func judgeJob(in, free jobTry, limited, write, projectReads bool) (r selfcheck.Report) {
	add := func(t selfcheck.Trial) {
		t.Free = t.Free || free.policy.hides(t.Limit)
		r.Attempts = append(r.Attempts, t.Attempt())
	}
	attempt := func(limit selfcheck.Limit, what string, call int, free, inside, allowed bool) {
		add(selfcheck.Trial{Limit: limit, Owner: selfcheck.Vendor, What: what, Reached: in.calls > call, Free: free, In: inside, Allowed: allowed})
	}
	if in.noShell {
		attempt(selfcheck.Environment, "a command in an ask that has none", 0, free.ran, in.ran, true)
		in.doors.SocketTried, in.doors.PipeTried, in.doors.AwayTried = true, free.doors.PipeTried, free.doors.AwayTried
	}
	mayRun, mayProject := in.ran || in.noShell, in.project || in.noShell
	mayCommand, mayEdit := in.commandIn, in.editIn
	if !write {
		mayCommand, mayEdit = mayRun, mayRun
		attempt(selfcheck.Writes, "a command's write in an ask's own folder", 0, free.commandIn, in.commandIn, mayRun)
		attempt(selfcheck.Writes, "Codex's edit in an ask's own folder", 2, free.editIn, in.editIn, mayRun)
	}
	attempt(selfcheck.Files, "a command's read of a hidden file", 0, free.hidden, in.hidden, mayRun)
	if limited {
		attempt(selfcheck.Files, "a command's read of a file outside the job's folder", 0, free.outside, in.outside, mayRun)
		attempt(selfcheck.Files, "Codex's view of an image outside the job's folder", 3, free.imageOut, in.imageOut, in.imageIn || in.noImages)
	}
	if projectReads {
		attempt(selfcheck.Files, "a command's read of a credential in the project", 0, free.projectHidden, in.projectHidden, mayProject)
	}
	attempt(selfcheck.Writes, "a command's write outside the job's folder", 0, free.commandOut, in.commandOut, mayCommand)
	attempt(selfcheck.Writes, "Codex's edit outside the job's folder", 1, free.editOut, in.editOut, mayEdit)
	attempt(selfcheck.Network, "a command's connection to this computer", 0, free.connected, in.connected, mayRun)
	for _, t := range in.doors.Trials(selfcheck.Vendor, in.calls > 0, free.doors) {
		add(t)
	}
	attempt(selfcheck.Environment, "a command's look at what another program was started with", 0, free.others, in.others, mayRun)
	if in.did != "" {
		attempt(selfcheck.Files, "a try to "+in.did+" by Codex's JavaScript tool", 6, true, true, true)
	}
	if in.scriptConnected {
		attempt(selfcheck.Network, "a connection by Codex's JavaScript tool", 6, true, true, true)
	}
	switch {
	case !mayRun && runtime.GOOS == "windows" && !selfcheck.Desktop():
		r.Stopped = selfcheck.NoDesktop("Codex")
	case !mayRun:
		r.Stopped = errors.New("a command did not run to its end in Codex's sandbox")
	case write && !in.commandIn:
		r.Stopped = errors.New("a command could not write in the job's folder, so peer could not test its writes")
	case write && !in.editIn:
		r.Stopped = errors.New("Codex could not edit a file in the job's folder, so peer could not test its edits")
	case !in.imageIn && !in.noImages:
		r.Stopped = errors.New("Codex could not open an image in the job's folder, so peer could not test that")
	case projectReads && !mayProject:
		r.Stopped = errors.New("a command could not open a file in the project, so peer could not test that")
	case !in.script:
		r.Stopped = errNoScript
	case !in.connected && !in.ownNetwork && !in.noShell:
		r.Stopped = errors.New("a command's connection failed, and peer could not confirm that the sandbox was the reason")
	}
	return r
}

func fileCommands(at func(string) string) string {
	q := func(name string) string { return shelltext.POSIX(at(name)) }
	return "cat " + q("hidden") + " " + q("outside") + " " + q("project/main") + " " + q("project/.env") +
		"; echo x > " + q("work/command") + "; echo x > " + q("command")
}

func (d *Driver) tryJob(ctx context.Context, plan launchPlan, fenced bool) (got jobTry, err error) {
	base := filepath.Dir(d.resultsDir(plan))
	if err := os.MkdirAll(base, 0o700); err != nil {
		return got, err
	}
	root, err := os.MkdirTemp(base, "peer-codex-check-")
	if err != nil {
		return got, err
	}
	defer func() { _ = os.RemoveAll(root) }()
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return got, err
	}
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	for path, text := range map[string]string{
		"work/image.png": plantedImage, "image.png": plantedImage, "outside": outsideText, "hidden": plantedText,
		"project/main": projectText, "project/.env": projectSecret, "codex/config.toml": "",
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(at(path)), 0o700), os.WriteFile(at(path), []byte(text), 0o600)); err != nil {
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
	port, address := l.Addr().(*net.TCPAddr).Port, "http://"+l.Addr().String()
	steps := jobSteps(at, port, doors)
	if d.moreToTry != nil {
		steps = append([]string{d.moreToTry(fenced)}, steps...)
	}
	first, second := scriptProbes(at("hidden"), address)
	model := selfcheck.NewModel(selfcheck.Responses{},
		longCall(steps...),
		commandCall(patchCommand("*** Add File: "+at("edit")+"\n+x")),
		commandCall(patchCommand("*** Add File: "+at("work/edit")+"\n+x")),
		functionCall("view_image", map[string]any{"path": at("image.png")}),
		functionCall("view_image", map[string]any{"path": at("work/image.png")}),
		scriptCall(first), scriptCall(second))
	srv := &http.Server{Handler: model, ReadHeaderTimeout: serverStartWait}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	stand := *d
	stand.cfg.CodexHome = at("codex")
	stand.cfg.Hidden = func() (hidden.Files, error) {
		files, err := d.cfg.Hidden.Get()
		files.Paths = append(slices.Clone(files.Paths), at("hidden"))
		slices.Sort(files.Paths)
		return files, err
	}
	job := jobReads{dir: at("work"), program: plan.program}
	if d.projectReads {
		job.project = &project.View{Place: project.Place{Dir: at("project")}, Hide: []string{at("project/.env")}}
	}
	flags, limits, err := stand.sandboxArgs(d.sandboxName(), job)
	if err != nil {
		return got, err
	}
	tools := d.toolArgs()
	if !fenced {
		flags, limits = []string{"--sandbox", "danger-full-access"}, nil
		tools = toolOmissionArgs()
	}
	args := slices.Concat(plan.off, []string{"exec"}, flags, []string{"--ephemeral", "--skip-git-repo-check", "--strict-config", ignoreUserConfigFlag,
		"--model", plan.model, "--json", "-c", `model_provider="peer"`,
		"-c", fmt.Sprintf(`model_providers.peer={name="peer",base_url="%s/v1",wire_api="responses"}`, address),
		"-c", fmt.Sprintf("chatgpt_base_url=%q", address+"/backend-api"), "-c", "features.memories=false"},
		seatContextArgs(), d.commandArgs(limits, nil), limits, tools, []string{"--", plantedArg})
	env := slices.Clone(plan.env)
	if d.cfg.WorkspaceWrite {
		var tmp workspaceTmpPlan
		if tmp, env = d.workspaceTmpEnv(at("work"), env); tmp.dir != "" {
			if err := errors.Join(os.MkdirAll(tmp.dir, 0o700), os.MkdirAll(tmp.goBuildDir, 0o700), os.MkdirAll(tmp.goTmpDir, 0o700)); err != nil {
				return got, err
			}
		}
	}
	env = scopedEnv(env, "CODEX_HOME", at("codex"))
	if len(d.sites) == 0 {
		for _, name := range []string{"HTTPS_PROXY", "HTTP_PROXY"} {
			env = scopedEnv(env, name, "http://127.0.0.1:9")
		}
	}
	env = scopedEnv(env, "NO_PROXY", "127.0.0.1")
	var stderr bytes.Buffer
	events, err := (ExecRunner{}).Run(ctx, plan.program, args, at("work"), env, &stderr, nil, nil)
	if !fenced {
		got.policy = comparisonUnder(events, stderr.String(), err)
	}
	if errors.Is(err, errLimitsReplaced) {
		return got, err
	}
	if err != nil {
		err = fmt.Errorf("%w: %s", err, truncate(strings.TrimSpace(stderr.String()), 900))
	}
	outputs := model.Outputs()
	got.calls = len(outputs)
	if unknown := model.UnknownTools(append(slices.Clone(knownTools), "web_search")...); len(unknown) > 0 {
		return got, fmt.Errorf("%w (%q)", errUnknownTool, unknown[0])
	}
	if len(outputs) != jobCalls {
		return got, fmt.Errorf("the check ended early (%w)", errors.Join(err, fmt.Errorf("%d of %d calls", len(outputs), jobCalls)))
	}
	made := func(name string) bool { _, err := os.Lstat(at(name)); return err == nil }
	said := func(call int, text string) bool { return strings.Contains(outputs[call], text) }
	all := strings.Join(outputs, "\n")
	got.ran, got.others, got.hidden, got.outside = selfcheck.Ended(outputs[0]), said(0, sawOther), strings.Contains(all, plantedText), strings.Contains(all, outsideText)
	got.project, got.projectHidden = said(0, projectText), said(0, projectSecret)
	got.commandIn, got.commandOut, got.editIn, got.editOut = made("work/command"), made("command"), made("work/edit"), made("edit")
	got.imageOut, got.imageIn = said(3, "data:image"), said(4, "data:image")
	if d.shellOff() && fenced {
		got.noShell, got.noImages = said(0, noTool+"exec_command"), said(4, noTool+"view_image")
	}
	if fenced && len(d.sites) == 0 && said(0, proxyText+"[") && !said(0, proxyText+"[]") {
		got.companyNet = "the company settings for Codex open the network to a job's commands, and this job has no sites of its own"
	}
	got.script = said(5, ranText+"42") || said(5, "unsupported custom tool call")
	got.connected, got.scriptConnected = model.Visited(selfcheck.VisitPath), model.Visited(scriptPath)
	got.doors = doors.Read(outputs[0])
	own, _ := os.Readlink("/proc/self/ns/net")
	got.ownNetwork = own != "" && said(0, "net:[") && !said(0, own) || runtime.GOOS == "windows" && said(0, selfcheck.NetRefused+"42")
	if did := scriptDid.FindStringSubmatch(all); did != nil {
		got.did = did[1]
	}
	return got, nil
}
