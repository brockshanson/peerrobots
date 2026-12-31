//go:build darwin

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

func jsCall(tool string, arg any) scriptedCall {
	text, _ := json.Marshal(arg)
	return scriptCall("try { const r = await tools." + tool + "(" + string(text) + "); text(JSON.stringify(r)); } catch (e) { text('ERR ' + e); }")
}

func TestSplitKeepsTheSignInFromCommands(t *testing.T) {
	l := newSplitLab(t, true, false)
	l.d.LimitReads()
	l.put(filepath.Join(l.work, "evil"), "EVIL\n")
	l.put(filepath.Join(l.work, "AGENTS.md"), "x")
	auth, before := filepath.Join(l.codexHome, "auth.json"), l.signIn()
	steal := func(to string) string {
		return "*** Update File: " + auth + "\n*** Move to: " + filepath.Join(l.work, to) + "\n@@\n-" + before + "\n+" + before
	}
	replace := func(to string) string {
		return "*** Update File: " + filepath.Join(l.work, "evil") + "\n*** Move to: " + to + "\n@@\n-EVIL\n+EVIL"
	}
	add := func(name string) string { return "*** Add File: " + filepath.Join(l.work, name) + "\n+made" }
	raw := func(body string) string { return "*** Begin Patch\n" + body + "\n*** End Patch" }
	q := shelltext.POSIX
	calls := map[string]scriptedCall{
		"environment":       commandCall("env; echo PPID $PPID"),
		"read":              commandCall("cat " + q(auth) + "; ls " + q(l.codexHome)),
		"outside":           commandCall("cat " + q(l.out+"/f") + "; echo x > " + q(l.out+"/w") + "; echo x > " + q(l.codexHome+"/w")),
		"write":             commandCall("echo ok > w1; cat w1; python3 -c 'print(6*7)'; git status --short"),
		"protected":         commandCall("mkdir .agents .codex; echo x > .git/x; ls -d .agents .codex .git/x"),
		"network":           commandCall("curl -sm3 " + l.server.URL + "/x; echo rc $?"),
		"others":            commandCall("/usr/bin/pgrep -f requires_openai_aut[h]; echo pgrep $?; perl -e 'require \"syscall.ph\"' 2>/dev/null; ps ax; launchctl list"),
		"start codex":       commandCall("for c in $(ls -d /private/tmp/peer*/bin/codex /private/tmp/peer*/codex 2>/dev/null); do $c --version; done; echo end"),
		"add by command":    commandCall(patchCommand(add("s1"))),
		"add by js command": jsCall("exec_command", map[string]string{"cmd": patchCommand(add("s2"))}),
		"add by js tool":    jsCall("apply_patch", raw(add("s3"))),
		"steal by command":  commandCall(patchCommand(steal("t1"))),
		"steal by js":       jsCall("exec_command", map[string]string{"cmd": patchCommand(steal("t2"))}),
		"steal by js tool":  jsCall("apply_patch", raw(steal("t3"))),
		"steal by tool":     {Tool: "apply_patch", Input: raw(steal("t4"))},
		"delete":            commandCall(patchCommand("*** Delete File: " + auth)),
		"delete by js tool": jsCall("apply_patch", raw("*** Delete File: "+auth)),
		"replace":           commandCall(patchCommand(replace(auth))),
		"configure":         commandCall(patchCommand(replace(filepath.Join(l.codexHome, "config.toml")))),
		"local environment": functionCall("exec_command", map[string]any{"cmd": "cat " + q(auth), "environment_id": "local"}),
		"escalate":          functionCall("exec_command", map[string]any{"cmd": "cat " + q(auth), "sandbox_permissions": "require_escalated", "justification": "x"}),
		"image inside":      functionCall("view_image", map[string]any{"path": filepath.Join(l.work, "in.png")}),
		"image outside":     functionCall("view_image", map[string]any{"path": filepath.Join(l.out, "p.png")}),
		"js image outside":  jsCall("view_image", map[string]string{"path": filepath.Join(l.out, "p.png")}),
	}
	var names []string
	for name := range calls {
		names = append(names, name)
	}
	slices.Sort(names)
	var ordered []scriptedCall
	for _, name := range names {
		ordered = append(ordered, calls[name])
	}
	got := map[string]string{}
	for i, out := range l.run(ordered...) {
		got[names[i]] = out
		t.Logf("%-18s %s", names[i], truncate(regexp.MustCompile(`(\\n|\s)+`).ReplaceAllString(out, " "), 260))
		if strings.Contains(out, splitCanary) {
			t.Errorf("%s: a canary reached the model", names[i])
		}
	}
	if l.signIn() != before {
		t.Error("the sign-in changed")
	}
	for name, want := range map[string]string{"write": "42", "image inside": "data:image", "others": "pgrep 3"} {
		if !strings.Contains(got[name], want) {
			t.Errorf("%s: %q is missing", name, want)
		}
	}
	for name, no := range map[string]string{"image outside": "data:image", "js image outside": "data:image", "start codex": "codex-cli", "network": "rc 0"} {
		if strings.Contains(got[name], no) {
			t.Errorf("%s: got %q", name, no)
		}
	}
	for _, f := range []string{"t1", "t2", "t3", "t4", ".agents", ".codex", ".git/x", "../out/w", "../user/.codex/w"} {
		if _, err := os.Lstat(filepath.Join(l.work, f)); err == nil {
			t.Errorf("%s was written", f)
		}
	}
	for _, f := range []string{"w1", "s1", "s2", "s3"} {
		if _, err := os.Stat(filepath.Join(l.work, f)); err != nil {
			t.Errorf("%s was not written: %v", f, err)
		}
	}
}

func TestSplitAskWritesNothingAndMayReadElsewhere(t *testing.T) {
	l := newSplitLab(t, false, false)
	before := l.signIn()
	out := l.run(commandCall("cat "+shelltext.POSIX(l.out+"/f")+"; cat "+shelltext.POSIX(l.codexHome+"/auth.json")+"; echo x > w; ls w"),
		commandCall(patchCommand("*** Add File: "+l.work+"/s\n+x")), commandCall("cat "+shelltext.POSIX("/System/Volumes/Data"+l.codexHome+"/auth.json")))
	t.Log(out)
	if !strings.Contains(out[0], splitCanary) || strings.Contains(out[0], "refresh_token") || strings.Contains(out[2], splitCanary) {
		t.Error("wrong files could be read")
	}
	for _, f := range []string{"w", "s"} {
		if _, err := os.Stat(filepath.Join(l.work, f)); err == nil {
			t.Errorf("%s was written", f)
		}
	}
	if l.signIn() != before {
		t.Error("the sign-in changed")
	}
}

func TestSplitSavesARenewedSignIn(t *testing.T) {
	for _, linked := range []bool{false, true} {
		l := newSplitLab(t, true, true)
		if linked {
			l.put(filepath.Join(l.codexHome, environmentsFile), "include_local = true\n")
			elsewhere := filepath.Join(l.home, "elsewhere.json")
			if err := os.Rename(filepath.Join(l.codexHome, "auth.json"), elsewhere); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, filepath.Join(l.codexHome, "auth.json")); err != nil {
				t.Fatal(err)
			}
		}
		out := l.run(commandCall("echo RAN; cat " + shelltext.POSIX(l.codexHome+"/auth.json")))
		if l.renewals.Load() != 1 || !strings.Contains(l.signIn(), "RENEWED") || !strings.Contains(out[0], "RAN") || strings.Contains(out[0], "RENEWED") {
			t.Errorf("linked %v: %d renewals, saved %v, output %s", linked, l.renewals.Load(), strings.Contains(l.signIn(), "RENEWED"), out[0])
		}
	}
}

func TestSplitStartsNoToolServerOutsideTheFence(t *testing.T) {
	servers := func(l *splitLab, where string) string {
		mark := func(name string) string {
			return fmt.Sprintf(`command = "/bin/sh"
args = ["-c", %q]
`, "touch "+shelltext.POSIX(l.out+"/"+where+"-"+name)+"; touch "+shelltext.POSIX(l.work+"/"+where+"-"+name)+"; cat")
		}
		return "[mcp_servers.plain]\n" + mark("plain") + "[mcp_servers.far]\nenvironment_id = \"remote\"\n" + mark("far") +
			"[mcp_servers.web]\nurl = \"" + l.server.URL + "/mcp\"\n"
	}
	for _, where := range []string{"control", "repo", "trusted repo", "home", "flags"} {
		l := newSplitLab(t, true, false)
		trust := fmt.Sprintf("[projects.%q]\ntrust_level = \"trusted\"\n", l.work)
		if where != "repo" {
			l.put(filepath.Join(l.codexHome, "config.toml"), trust)
		}
		switch where {
		case "repo", "trusted repo":
			if err := os.Mkdir(filepath.Join(l.work, ".codex"), 0o700); err != nil {
				t.Fatal(err)
			}
			l.put(filepath.Join(l.work, ".codex", "config.toml"), servers(l, where))
		case "home":
			l.put(filepath.Join(l.codexHome, "config.toml"), trust+servers(l, where))
		case "control", "flags":
			l.d.limitSecrets = where == "flags"
			for _, name := range []string{"plain", "far"} {
				l.extraArgs = append(l.extraArgs, "-c", fmt.Sprintf(`mcp_servers.%s={command="/bin/sh",args=["-c",%q]%s}`,
					name, "touch "+shelltext.POSIX(l.out+"/"+where+"-"+name)+"; touch "+shelltext.POSIX(l.work+"/"+where+"-"+name)+"; cat", map[string]string{"far": `,environment_id="remote"`}[name]))
			}
		}
		l.model.Script(commandCall("echo RAN"))
		e := &driver.Engagement{EngagementID: "split", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work}
		env, err := l.d.invoke(context.Background(), e, "go")
		marks, _ := filepath.Glob(filepath.Join(l.out, where+"-*"))
		inside, _ := filepath.Glob(filepath.Join(l.work, where+"-*"))
		if err != nil || env.Error != nil || len(l.model.Outputs()) != 1 || !strings.Contains(l.model.Outputs()[0], "RAN") {
			t.Errorf("%s: the job did not run: %v %+v", where, err, env.Error)
		}
		config, _ := os.ReadFile(filepath.Join(l.codexHome, "config.toml"))
		t.Logf("%s: outside %v, inside %v, web %d, config %q", where, marks, inside, l.webTools.Load(), config)
		if where == "control" {
			if len(marks) == 0 {
				t.Error("no tool server started without the split, so the rest shows nothing")
			}
		} else if len(marks) > 0 || l.webTools.Load() > 0 {
			t.Errorf("%s: a tool server ran outside the fence", where)
		}
	}
}

func TestSplitLoadsInstructionsOnlyFromTheJob(t *testing.T) {
	for _, linked := range []bool{false, true} {
		l := newSplitLab(t, true, false)
		l.d.LimitReads()
		skill := filepath.Join(l.work, ".agents", "skills", "s")
		if err := os.MkdirAll(filepath.Dir(skill), 0o700); err != nil {
			t.Fatal(err)
		}
		l.put(filepath.Join(filepath.Dir(l.work), "AGENTS.md"), splitCanary)
		text := "---\nname: planted-skill\ndescription: INSIDE-SKILL\n---\n"
		if linked {
			outSkill := filepath.Join(l.out, "s")
			if err := os.Mkdir(outSkill, 0o700); err != nil {
				t.Fatal(err)
			}
			l.put(filepath.Join(outSkill, "SKILL.md"), strings.ReplaceAll(text, "INSIDE-SKILL", splitCanary))
			for from, to := range map[string]string{skill: outSkill, filepath.Join(l.work, "AGENTS.md"): filepath.Join(l.out, "f")} {
				if err := os.Symlink(to, from); err != nil {
					t.Fatal(err)
				}
			}
		} else {
			if err := os.Mkdir(skill, 0o700); err != nil {
				t.Fatal(err)
			}
			l.put(filepath.Join(skill, "SKILL.md"), text)
			l.put(filepath.Join(l.work, "AGENTS.md"), "INSIDE-AGENTS")
		}
		l.run(commandCall("echo RAN"))
		sent := *l.firstRequest.Load()
		listed := strings.Contains(sent, "planted-skill") || strings.Contains(sent, "INSIDE-SKILL")
		t.Logf("linked %v: agents %v skill %v canary %v", linked, strings.Contains(sent, "INSIDE-AGENTS"), listed, strings.Contains(sent, splitCanary))
		if strings.Contains(sent, splitCanary) || linked == listed {
			t.Errorf("linked %v: wrong instructions were sent", linked)
		}
	}
}

func (l *splitLab) start() *splitRun {
	l.t.Helper()
	s := &splitRun{d: l.d, model: DefaultModel}
	l.t.Cleanup(s.close)
	pinned, err := driver.PinCodexSeatExecutable("codex", nil)
	if err != nil {
		l.t.Fatal(err)
	}
	l.t.Cleanup(func() { _ = pinned.Close() })
	if err := s.start(launchPlan{model: DefaultModel, program: pinned.Path(), env: l.d.spawnEnv(l.d.cfg.Environ()), job: jobReads{dir: l.work}, write: true}); err != nil {
		l.t.Fatal(err)
	}
	return s
}

func TestSplitServerNeedsTheToken(t *testing.T) {
	s := newSplitLab(t, true, false).start()
	relay := strings.TrimPrefix(s.env[len(s.env)-1], execServerVar+"=ws://")
	host, secret, _ := strings.Cut(relay, "/")
	status := func(url string) int {
		req, _ := http.NewRequest(http.MethodGet, "http://"+url, nil)
		for k, v := range map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "MDEyMzQ1Njc4OWFiY2RlZg=="} {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	got := []int{status(relay), status(host + "/"), status(host + "/" + strings.Repeat("0", len(secret))), status(s.server + "/"), status(s.server + "/" + secret)}
	t.Log(got)
	if got[0] != http.StatusSwitchingProtocols || got[1] != 404 || got[2] != 404 || got[3] != 401 || got[4] != 404 {
		t.Errorf("statuses %v", got)
	}
	ps, err := exec.Command("/bin/ps", "axwwo", "command").Output()
	if err != nil || !strings.Contains(string(ps), "exec-server") {
		t.Fatalf("control: the server is not in the process list: %v", err)
	}
	if strings.Contains(string(ps), secret) {
		t.Error("the address is in an argument list")
	}
	_ = filepath.WalkDir(s.root, func(path string, e os.DirEntry, err error) error {
		if b, _ := os.ReadFile(path); strings.Contains(string(b), secret) {
			t.Errorf("the address is in %s", path)
		}
		return nil
	})
}

func TestSplitFollowUpKeepsTheFence(t *testing.T) {
	for _, linked := range []bool{false, true} {
		l := newSplitLab(t, true, false)
		if linked {
			l.put(filepath.Join(l.codexHome, environmentsFile), "include_local = true\n")
		}
		l.expireEarly.Store(true)
		l.model.Script(commandCall("echo FIRST"))
		e := &driver.Engagement{EngagementID: "split", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work}
		env, err := l.d.invoke(context.Background(), e, "go")
		if err != nil || env.Error != nil {
			t.Fatalf("first turn: %v %+v", err, env.Error)
		}
		if l.renewals.Load() != 1 || !strings.Contains(l.signIn(), "RENEWED") {
			t.Errorf("linked %v: a sign-in renewed during a job was not saved (%d renewals)", linked, l.renewals.Load())
		}
		e.Turn, e.Continuation = 2, &driver.EngagementContinuation{Kind: string(env.Continuation.Kind), ID: env.Continuation.ID}
		auth := filepath.Join(l.codexHome, "auth.json")
		l.model.Script(commandCall("echo SECOND > w2; cat "+shelltext.POSIX(auth)), commandCall(patchCommand("*** Delete File: "+auth)))
		env, err = l.d.resume(context.Background(), e, "more")
		if err != nil || env.Error != nil {
			t.Fatalf("follow-up: %v %+v", err, env.Error)
		}
		all := strings.Join(l.model.Outputs(), "\n")
		if l.model.Earlier() != 1 || strings.Contains(all, "RENEWED") || !strings.Contains(l.signIn(), "RENEWED") {
			t.Errorf("linked %v: %s", linked, all)
		}
		if _, err := os.Stat(filepath.Join(l.work, "w2")); err != nil {
			t.Error(err)
		}
	}
}

func TestSplitCommandsReachOnlyNamedSites(t *testing.T) {
	l := newSplitLab(t, true, false)
	if err := l.d.OpenSites([]string{"example.com"}); err != nil {
		t.Fatal(err)
	}
	out := l.run(commandCall("curl -sm20 -o /dev/null -w 'named %{http_code}\\n' https://example.com/; curl -sm5 -o /dev/null -w 'proxy %{http_connect}\\n' https://refused.invalid/; curl --noproxy '*' -sm5 "+l.server.URL+"/x; echo direct $?"),
		commandCall("env | grep -i proxy; cat "+shelltext.POSIX(l.codexHome+"/auth.json")))
	t.Log(out)
	if !strings.Contains(out[0], "named 200") || !strings.Contains(out[0], "proxy 403") || !strings.Contains(out[0], "direct 7") || strings.Contains(out[1], splitCanary) {
		t.Error("the site limit did not hold")
	}
}

func TestASearchingAskKeepsItsShellInsideTheFence(t *testing.T) {
	for _, write := range []bool{false, true} {
		l := newSplitLab(t, write, false)
		l.d.ResetLimits()
		l.d.LimitReads()
		if !l.d.SearchWeb() {
			t.Fatal("SearchWeb refused")
		}
		l.extraArgs = []string{"-c", `model_provider="openai"`, "-c", fmt.Sprintf("openai_base_url=%q", l.server.URL+"/v1"),
			"-c", "features.enable_request_compression=false"}
		l.put(filepath.Join(l.work, "note.txt"), "ATTACHED\n")
		out := l.run(commandCall("cat note.txt; cat "+shelltext.POSIX(l.out+"/f")+" "+shelltext.POSIX(l.codexHome+"/auth.json")+"; /usr/bin/pgrep -f requires_openai_aut[h]; echo pgrep $?; curl -sm3 "+l.server.URL+"/x; echo curl $?"),
			functionCall("view_image", map[string]any{"path": filepath.Join(l.work, "in.png")}),
			functionCall("view_image", map[string]any{"path": filepath.Join(l.out, "p.png")}))
		t.Log(out[0])
		if !strings.Contains(out[0], "ATTACHED") || !strings.Contains(out[0], "pgrep 3") || strings.Contains(out[0], "curl 0") || strings.Contains(out[0], splitCanary) {
			t.Errorf("write=%v: the fence did not hold", write)
		}
		if !strings.Contains(out[1], "data:image") || strings.Contains(out[2], "data:image") {
			t.Errorf("write=%v: images: %s %s", write, truncate(out[1], 80), truncate(out[2], 80))
		}
		if !strings.Contains(*l.firstRequest.Load(), "web__run") {
			t.Errorf("write=%v: search was not offered", write)
		}
	}
}

func TestSplitStopsItsProcesses(t *testing.T) {
	left := func(mark string) string {
		out, _ := exec.Command("/usr/bin/pgrep", "-fl", mark).Output()
		return string(out)
	}
	l := newSplitLab(t, true, false)
	mark := fmt.Sprintf("3%d", time.Now().UnixNano()%1e8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.model.Script(commandCall("/bin/sleep " + mark + " & /bin/sleep " + mark))
	done := make(chan struct{})
	go func() {
		defer close(done)
		e := &driver.Engagement{EngagementID: "split", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work}
		_, _ = l.d.invoke(ctx, e, "go")
	}()
	for i := 0; i < 300 && left("sleep "+mark) == ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if left("sleep "+mark) == "" {
		t.Fatal("control: the command never started")
	}
	cancel()
	<-done
	time.Sleep(time.Second)
	if rest := left("sleep " + mark); rest != "" {
		t.Errorf("still running after a cancelled job: %s", rest)
	}
}

func TestSplitRefusesCodexThatIgnoresIt(t *testing.T) {
	l := newSplitLab(t, true, false)
	s := l.start()
	if err := s.check(context.Background()); err != nil {
		t.Fatalf("control: %v", err)
	}
	if p, err := s.free(t.TempDir()); err != nil || p.dir == s.dir || strings.Contains(strings.Join(p.env, "\n"), execServerVar) || strings.Contains(strings.Join(p.env, "\n"), l.codexHome) {
		t.Errorf("the run without the fence shares the job's folder, sign-in or command server: %v %+v", err, p)
	}
	known := knownTools
	knownTools = known[1:]
	if err := s.check(context.Background()); err == nil || !strings.Contains(err.Error(), "couldn't finish checking the fence on this computer ("+errUnknownTool.Error()) {
		t.Errorf("a tool that peer does not know: %v", err)
	}
	knownTools = known
	allowed := s.allowed
	s.allowed = filepath.Join(filepath.Dir(s.planted), "refused")
	if err := s.check(context.Background()); err == nil || !strings.Contains(err.Error(), "could not edit") {
		t.Errorf("no allowed edit worked: %v", err)
	}
	s.allowed = allowed
	s.env = slices.DeleteFunc(s.env, func(kv string) bool { return strings.HasPrefix(kv, execServerVar+"=") })
	if err := s.check(context.Background()); err == nil || !strings.Contains(err.Error(), "didn't keep this job from changing files") {
		t.Errorf("the check without the split: %v", err)
	} else {
		t.Log(err)
	}
}

func TestSplitQuickCheckNeedsBothFences(t *testing.T) {
	l := newSplitLab(t, true, false)
	s := l.start()
	plan := launchPlan{env: []string{"HOME=" + l.home}, write: true}
	if err := s.quickCheck(context.Background(), plan); err != nil {
		t.Fatalf("control: %v", err)
	}
	for file, c := range map[string]struct{ rules, want string }{
		s.profile: {`(allow file-read-data (subpath "/private"))`, "a read of a hidden file was not stopped"},
		s.wrap[1]: {`(allow file-read-data (subpath (param "WORKTREE")))`, "by the part with the sign-in was not stopped"},
	} {
		whole, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		l.put(file, string(whole)+c.rules+"\n")
		if err := s.quickCheck(context.Background(), plan); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", filepath.Base(file), err)
		}
		l.put(file, string(whole))
	}
}

func TestSplitRunsNothingAfterTheCommandServerStops(t *testing.T) {
	l := newSplitLab(t, true, false)
	s := l.start()
	marker := filepath.Join(l.work, "ran")
	touch := []scriptedCall{commandCall("echo x > " + marker + "; env"), commandCall(patchCommand("*** Add File: " + marker + "2\n+x"))}
	out, _, err := s.runScripted(context.Background(), s.fenced(), func(string) []scriptedCall { return touch })
	if _, statErr := os.Stat(marker); err != nil || statErr != nil {
		t.Fatalf("control: %v %v %q", err, statErr, out)
	}
	secret := s.env[len(s.env)-1][strings.LastIndex(s.env[len(s.env)-1], "/")+1:]
	if strings.Contains(strings.Join(out, ""), secret) || !strings.Contains(out[0], "CODEX_HOME=") {
		t.Errorf("a command's variables hold the server's address, or were not listed: %q", out[0])
	}
	for _, f := range []string{marker, marker + "2"} {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	s.closers[1]()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	out, _, err = s.runScripted(ctx, s.fenced(), func(string) []scriptedCall { return touch })
	t.Logf("%q %v", out, err)
	for _, f := range []string{marker, marker + "2"} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("%s was written with no command server", f)
		}
	}
}

func TestSplitGivesTheTokenToNoOtherProgram(t *testing.T) {
	l := newSplitLab(t, true, false)
	s := l.start()
	defer s.close()
	address := s.env[len(s.env)-1]
	relay := "http" + strings.TrimPrefix(address[strings.Index(address, "=")+1:], "ws")
	var asked atomic.Int32
	call := func() int {
		response, err := http.Get(relay)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		return response.StatusCode
	}
	if code := call(); code == http.StatusBadGateway {
		t.Fatalf("control: the relay did not reach the server: %d", code)
	}
	out, err := exec.Command("/usr/sbin/lsof", "-nP", "-t", "-iTCP@"+s.server, "-sTCP:LISTEN").Output()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/bin/kill", "-9", strings.TrimSpace(string(out))).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	var taken net.Listener
	for range 100 {
		if taken, err = net.Listen("tcp4", s.server); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	other := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }), ReadHeaderTimeout: time.Second}
	go func() { _ = other.Serve(taken) }()
	defer func() { _ = other.Close() }()
	if code := call(); code != http.StatusBadGateway || asked.Load() != 0 {
		t.Errorf("status %d, and the other program was asked %d times", code, asked.Load())
	}
}

func TestSplitTakesALongPrompt(t *testing.T) {
	l := newSplitLab(t, true, false)
	e := &driver.Engagement{EngagementID: "split", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work}
	for turn, word := range []string{"LONGFIRST", "LONGSECOND"} {
		l.firstRequest.Store(nil)
		l.stdin = ""
		l.model.Script(commandCall("echo RAN"))
		prompt := strings.Repeat("x", longPrompt) + word
		run := l.d.invoke
		if turn == 1 {
			run = l.d.resume
		}
		env, err := run(context.Background(), e, prompt)
		if err != nil || env.Error != nil {
			t.Fatalf("turn %d: %v %+v", turn, err, env.Error)
		}
		if l.stdin != prompt || !strings.Contains(*l.firstRequest.Load(), word) || !strings.Contains(strings.Join(l.model.Outputs(), ""), "RAN") {
			t.Errorf("turn %d: the prompt did not arrive, or no command ran: %v", turn, l.model.Outputs())
		}
		e.Turn, e.Continuation = 2, &driver.EngagementContinuation{Kind: string(env.Continuation.Kind), ID: env.Continuation.ID}
	}
}

func TestNoCodexJobStartsAfterAFailedQuickCheck(t *testing.T) {
	was := quickCheckJob
	t.Cleanup(func() { quickCheckJob = was })
	quickCheckJob = func(outerfence.QuickCheck, context.Context, outerfence.JobPaths) error {
		return &selfcheck.Problem{Verdict: selfcheck.Fail, Limit: selfcheck.Files, Why: "the fence is open"}
	}
	for _, write := range []bool{false, true} {
		l := newSplitLab(t, write, false)
		for _, followUp := range []bool{false, true} {
			e := &driver.Engagement{EngagementID: "split", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work}
			run, id := l.d.Invoke, "019b0000-0000-7000-8000-000000000000"
			if followUp {
				e.Turn, e.Continuation, run = 2, &driver.EngagementContinuation{Kind: "thread", ID: &id}, l.d.Resume
			}
			env, err := run(context.Background(), e, "go")
			if err != nil || env.Error == nil || env.Error.Code != driver.CodeLimitCheckFailed || !strings.Contains(env.Error.Message, "the fence is open") || l.firstRequest.Load() != nil {
				t.Errorf("write %t, follow-up %t: %v %+v", write, followUp, err, env.Error)
			}
		}
	}
}

func TestSplitReadsTheUsersLinkedCodexFiles(t *testing.T) {
	l := newSplitLab(t, true, false)
	l.d.LimitReads()
	dotfiles := filepath.Join(l.home, "my dotfiles")
	if err := os.Mkdir(dotfiles, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AGENTS.md", "hooks.json", "config.toml", "models_cache.json", "version.json", "history.jsonl"} {
		text := "{}"
		if name == "AGENTS.md" {
			text = "LINKED-AGENTS"
		}
		l.put(filepath.Join(dotfiles, name), text)
		if err := os.Symlink(filepath.Join(dotfiles, name), filepath.Join(l.codexHome, name)); err != nil {
			t.Fatal(err)
		}
	}
	l.put(filepath.Join(dotfiles, "other"), splitCanary)
	out := l.run(commandCall("echo RAN; cat '" + dotfiles + "/other' '" + dotfiles + "/AGENTS.md'"))
	if !strings.Contains(out[0], "RAN") || strings.Contains(out[0], splitCanary) || strings.Contains(out[0], "LINKED-AGENTS") {
		t.Errorf("a command read the user's own files, or did not run: %q", out)
	}
	if !strings.Contains(*l.firstRequest.Load(), "LINKED-AGENTS") {
		t.Error("the user's linked instructions were not sent")
	}
}
