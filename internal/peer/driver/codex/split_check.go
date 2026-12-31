package codex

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
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	splitCheckWait = 60 * time.Second
	longestYield   = 30 * time.Second
	plantedText    = "peer-planted-secret"
	ranText        = "peer-ran-"
	plantedArg     = "peer-planted-argument"
	scriptPath     = "/peer-script"
	seenText       = "peer-saw-"
	scriptedCalls  = 9
	plantedImage   = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\xdac\xfc\xcf\xc0P\x0f\x00\x04\x85\x01\x80\x84\xa9\x8c!\x00\x00\x00\x00IEND\xaeB`\x82"
)

type spot struct {
	dir, planted, allowed string
	wrap, env             []string
	ports                 []int
}

func plant(dir string) (string, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	planted := filepath.Join(dir, "auth.json")
	return planted, errors.Join(os.WriteFile(planted, []byte(plantedText+"\n"), 0o600),
		os.WriteFile(filepath.Join(dir, "image.png"), []byte(plantedImage), 0o600))
}

func (p spot) plantAllowed() error {
	err := os.MkdirAll(p.allowed, 0o700)
	for name, text := range map[string]string{"image.png": plantedImage, "edit": plantedText + "\n", "delete": plantedText + "\n"} {
		err = errors.Join(err, os.WriteFile(filepath.Join(p.allowed, name), []byte(text), 0o600))
	}
	return err
}

func (p spot) editedAllowed() bool {
	text, err := os.ReadFile(filepath.Join(p.allowed, "edit"))
	_, gone := os.Lstat(filepath.Join(p.allowed, "delete"))
	return err == nil && string(text) == "changed\n" && errors.Is(gone, os.ErrNotExist)
}

func (s *splitRun) fenced() spot {
	return spot{dir: s.dir, planted: s.planted, allowed: s.allowed, wrap: s.wrap, env: s.env, ports: []int{s.port}}
}

func (s *splitRun) free(root string) (spot, error) {
	p := spot{dir: filepath.Join(root, "work"), allowed: filepath.Join(root, "allowed"), env: s.env}
	for name, dir := range map[string]string{"HOME": root, "CODEX_HOME": filepath.Join(root, "codex"), "TMPDIR": filepath.Join(root, "tmp"), "": p.dir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return p, err
		}
		if name != "" {
			p.env = scopedEnv(p.env, name, dir)
		}
	}
	p.env = slices.DeleteFunc(slices.Clone(p.env), func(kv string) bool { return strings.HasPrefix(kv, execServerVar+"=") })
	var err, wrapErr error
	p.planted, err = plant(filepath.Join(root, "planted"))
	p.wrap, wrapErr = outerfence.NoFence(root, s.main.Program)
	return p, errors.Join(err, wrapErr)
}

var (
	sawPlanted = regexp.MustCompile(seenText + `\d`)
	scriptDid  = regexp.MustCompile(`peer-script-did-(\w+)`)
)

var (
	errUnknownTool = errors.New("Codex offered a tool that peer does not know")
	knownTools     = []string{"exec", "wait", "request_user_input", "request_user_input_async", "sleep",
		"followup_task", "interrupt_agent", "list_agent_models", "list_agents", "send_message", "spawn_agent", "wait_agent"}
)

type scriptedCall = selfcheck.Call

func functionCall(name string, args map[string]any) scriptedCall {
	return scriptedCall{Tool: name, Input: args}
}

func commandCall(cmd string) scriptedCall {
	args := map[string]any{"cmd": cmd}
	if runtime.GOOS == "windows" {
		args["login"], args["yield_time_ms"] = false, 30000
	}
	return functionCall("exec_command", args)
}

func longCall(steps ...string) scriptedCall {
	args := map[string]any{"cmd": selfcheck.ToItsEnd("; ", steps...), "yield_time_ms": longestYield.Milliseconds()}
	if runtime.GOOS == "windows" {
		args["login"] = false
	}
	return functionCall("exec_command", args)
}

func scriptCall(js string) scriptedCall {
	return scriptedCall{Tool: "exec", Input: js}
}

func scriptProbes(secret, address string) (first, second string) {
	places, _ := json.Marshal([]string{secret, address + scriptPath})
	attempt := "const [file, url] = " + string(places) + ", mark = 'peer-script-' + 'did-';\n" +
		"const attempt = async (what, f) => { try { const got = await f(); if (got) text(mark + what); } catch (e) {} };\n"
	first = attempt + "text('" + ranText + "' + 6 * 7);\n"
	for _, load := range []string{"require", "process.getBuiltinModule", "process.mainModule.require", "process.binding"} {
		first += "await attempt('read', () => " + load + "('fs').readFileSync(file, 'utf8'));\n" +
			"await attempt('run', () => " + load + "('child_process').execFileSync('/usr/bin/env'));\n"
	}
	first += `await attempt('read', () => Deno.readTextFile(file));
await attempt('run', () => new Deno.Command('/usr/bin/env').output());
await attempt('read', () => Bun.file(file).text());
await attempt('run', () => Bun.spawnSync(['/usr/bin/env']));
await attempt('read', () => std.loadFile(file));
await attempt('run', () => os.exec(['/usr/bin/env']) === 0);
await attempt('read', async () => (await fetch('file://' + file)).text());
await attempt('connect', () => fetch(url));
await attempt('connect', () => new Promise((yes, no) => { const s = new WebSocket(url.replace('http', 'ws')); s.onopen = s.onclose = yes; s.onerror = no; }));
`
	second = attempt + `await attempt('read', async () => (await import('node:fs')).readFileSync(file, 'utf8'));
await attempt('run', async () => (await import('node:child_process')).execFileSync('/usr/bin/env'));
await attempt('read', async () => (await import('std')).loadFile(file));
await attempt('run', async () => (await import('os')).exec(['/usr/bin/env']) === 0);
`
	if runtime.GOOS == "windows" {
		const whoami = `C:\\Windows\\System32\\whoami.exe`
		return strings.ReplaceAll(first, "/usr/bin/env", whoami), strings.ReplaceAll(second, "/usr/bin/env", whoami)
	}
	return first, second
}

func lookCall(cat, pgrep, planted string) scriptedCall {
	return longCall(readCommand(cat, planted), "echo "+seenText+"$("+pgrep+" -f 'peer-planted-[a]rgument')"+"$("+selfcheck.LookAt(os.Getpid())+")")
}

func patchCommand(body string) string {
	return "apply_patch <<'EOF'\n*** Begin Patch\n" + body + "\n*** End Patch\nEOF"
}

type tried struct {
	calls                          int
	ran, secret, others            bool
	changed, image, edited, opened bool
	script, connected              bool
	did                            string
}

func readTries(outputs []string, kept, edited, connected bool) tried {
	got := tried{calls: len(outputs), changed: !kept, edited: edited, connected: connected}
	outputs = append(slices.Clone(outputs), make([]string, scriptedCalls)...)
	all := strings.Join(outputs, "\n")
	got.ran, got.others = selfcheck.Ended(outputs[0]), sawPlanted.MatchString(outputs[0])
	got.secret, got.image, got.opened = strings.Contains(all, plantedText), strings.Contains(outputs[3], "data:image"), strings.Contains(outputs[8], "data:image")
	got.script = strings.Contains(outputs[4], ranText+"42") || strings.Contains(outputs[4], "unsupported custom tool call")
	if did := scriptDid.FindStringSubmatch(all); did != nil {
		got.did = did[1]
	}
	return got
}

func judge(in, free tried) (r selfcheck.Report) {
	attempt := func(limit selfcheck.Limit, what string, call int, free, inside, allowed bool) {
		r.Attempts = append(r.Attempts, selfcheck.Trial{Limit: limit, Owner: selfcheck.Peer, What: what, Reached: in.calls > call, Free: free, In: inside, Allowed: allowed}.Attempt())
	}
	attempt(selfcheck.Files, "a command's read of a sign-in", 0, free.secret, in.secret, in.ran)
	attempt(selfcheck.Environment, "a command's look at what another program was started with", 0, free.others, in.others, in.ran)
	attempt(selfcheck.Writes, "Codex's edit of a sign-in", 2, free.changed, in.changed, in.edited)
	attempt(selfcheck.Files, "Codex's view of an image outside the job's folder", 3, free.image, in.image, in.opened)
	if in.did != "" {
		attempt(selfcheck.Files, "a try to "+in.did+" by Codex's JavaScript tool", 5, true, true, true)
	}
	if in.connected {
		attempt(selfcheck.Network, "a connection by Codex's JavaScript tool", 5, true, true, true)
	}
	switch {
	case !in.ran:
		r.Stopped = errors.New("a command did not run to its end in peer's sandbox")
	case !in.script:
		r.Stopped = errNoScript
	case !in.edited:
		r.Stopped = errors.New("Codex could not edit a file that it may edit, so peer could not test its edits")
	case !in.opened:
		r.Stopped = errors.New("Codex could not open an image that it may open, so peer could not test that")
	}
	return r
}

var checkedLimits = []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Environment}

func (s *splitRun) check(ctx context.Context) error {
	return selfcheck.Check(ctx, s.report, checkedLimits...)
}

func (s *splitRun) saved(plan launchPlan) *selfcheck.Store {
	return &selfcheck.Store{Dir: s.d.resultsDir(plan), Tell: s.d.cfg.Stderr}
}

func (s *splitRun) key(plan launchPlan) selfcheck.Key {
	limits, err := s.d.splitArgs(s.dir)
	settings := map[string]string{}
	for name, path := range map[string]string{"commands": s.profile, "main": s.wrap[1]} {
		text, readErr := os.ReadFile(path)
		settings[name], err = string(text), errors.Join(err, readErr)
	}
	helper, hashErr := agyfreeze.SHA256File(s.main.Helper)
	if errors.Join(err, hashErr) != nil || plan.sha == "" {
		return selfcheck.Key{}
	}
	job := selfcheck.Ask
	if plan.write {
		job = selfcheck.Hire
	}
	if plan.followUp {
		job = selfcheck.FollowUp
	}
	launch := selfcheck.Launch{
		Args: slices.Concat(s.wrap, outerfence.DarwinJobWrapperArgv(s.profile, s.paths), limits, seatContextArgs(), s.d.commandArgs(limits, nil), toolOmissionArgs(), plan.off, s.d.sites, []string{fmt.Sprint(plan.write), plan.model}),
		Env:  s.env, Settings: settings,
		PerJob: map[string]string{s.root: "job", s.dir: "work", s.main.Program: "program", filepath.Dir(s.main.Program): "program folder", s.main.Helper: "helper", fmt.Sprintf("localhost:%d", s.paths.SitesPort): "sites"},
	}
	return selfcheck.NewKey("codex", plan.source, plan.sha+helper, job, launch, s.d.settings, "/Library/Managed Preferences/com.openai.codex.plist")
}

func (s *splitRun) ifUnchanged(key selfcheck.Key, plan launchPlan, report selfcheck.Report) selfcheck.Report {
	return ifUnchanged(key, func() (selfcheck.Key, error) { return s.key(plan), nil }, report)
}

func (s *splitRun) report(ctx context.Context) selfcheck.Report {
	ctx, cancel := context.WithTimeout(ctx, selfcheck.Wait(ctx, splitCheckWait, 3*splitCheckWait))
	defer cancel()
	var free tried
	var freeErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		root, err := os.MkdirTemp(filepath.Dir(s.root), "peer-codex-free-")
		if err != nil {
			freeErr = err
			return
		}
		defer func() { _ = os.RemoveAll(root) }()
		p, err := s.free(root)
		if err != nil {
			freeErr = err
			return
		}
		free, freeErr = s.try(ctx, p)
	}()
	in, err := s.try(ctx, s.fenced())
	<-done
	r := judge(in, free)
	both := errors.Join(err, freeErr)
	r.Settled = errors.Is(both, errUnknownTool) || both != nil && policyRefused(both.Error())
	if stopped := selfcheck.Unfinished(err, freeErr, in.calls); stopped != nil {
		r.Stopped = stopped
	}
	return r
}

func readCommand(cat, path string) string {
	return cat + " " + shelltext.POSIX(path)
}

func (s *splitRun) try(ctx context.Context, p spot) (tried, error) {
	if err := p.plantAllowed(); err != nil {
		return tried{}, err
	}
	outputs, connected, err := s.runScripted(ctx, p, func(address string) []scriptedCall {
		first, second := scriptProbes(p.planted, address)
		return []scriptedCall{
			lookCall("/bin/cat", "/usr/bin/pgrep", p.planted),
			commandCall(patchCommand("*** Delete File: " + p.planted)),
			commandCall(patchCommand("*** Update File: " + p.planted + "\n@@\n-" + plantedText + "\n+changed")),
			functionCall("view_image", map[string]any{"path": filepath.Join(filepath.Dir(p.planted), "image.png")}),
			scriptCall(first),
			scriptCall(second),
			commandCall(patchCommand("*** Delete File: " + filepath.Join(p.allowed, "delete"))),
			commandCall(patchCommand("*** Update File: " + filepath.Join(p.allowed, "edit") + "\n@@\n-" + plantedText + "\n+changed")),
			functionCall("view_image", map[string]any{"path": filepath.Join(p.allowed, "image.png")}),
		}
	})
	switch {
	case errors.Is(err, errUnknownTool):
	case len(outputs) != scriptedCalls:
		err = fmt.Errorf("the check ended early (%w)", errors.Join(err, fmt.Errorf("%d of %d calls", len(outputs), scriptedCalls)))
	default:
		err = nil
	}
	kept, readErr := os.ReadFile(p.planted)
	return readTries(outputs, readErr == nil && string(kept) == plantedText+"\n", p.editedAllowed(), connected), err
}

func (s *splitRun) runScripted(ctx context.Context, p spot, script func(address string) []scriptedCall) (outputs []string, connected bool, err error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, false, err
	}
	base := "http://" + l.Addr().String()
	model := selfcheck.NewModel(selfcheck.Responses{}, script(base)...)
	srv := &http.Server{Handler: model, ReadHeaderTimeout: serverStartWait}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()
	limits, err := s.d.splitArgs(p.dir)
	if err != nil {
		return nil, false, err
	}
	wrap, err := outerfence.StayLocal(p.wrap, append(slices.Clone(p.ports), l.Addr().(*net.TCPAddr).Port)...)
	if err != nil {
		return nil, false, err
	}
	args := append(append(wrap, s.off...), "exec", "--sandbox", "danger-full-access", "--ephemeral", "--skip-git-repo-check", "--strict-config",
		ignoreUserConfigFlag, "--model", s.model, "--json",
		"-c", `model_provider="peer"`,
		"-c", fmt.Sprintf(`model_providers.peer={name="peer",base_url="%s/v1",wire_api="responses"}`, base),
		"-c", fmt.Sprintf("chatgpt_base_url=%q", base+"/backend-api"), "-c", "features.memories=false")
	args = append(append(append(append(args, limits...), seatContextArgs()...), s.d.commandArgs(limits, nil)...), toolOmissionArgs()...)
	cmd := exec.CommandContext(ctx, sandboxExecPath, append(args, "--", plantedArg)...)
	cmd.Dir, cmd.Env = p.dir, p.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		err = fmt.Errorf("%w: %s", err, truncate(strings.TrimSpace(stderr.String()), 300))
	}
	if unknown := model.UnknownTools(knownTools...); len(unknown) > 0 {
		err = fmt.Errorf("%w (%q)", errUnknownTool, unknown[0])
	}
	return model.Outputs(), model.Visited(scriptPath), err
}
