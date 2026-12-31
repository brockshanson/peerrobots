package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func splitDriver(t *testing.T, platform string, fr *fakeRunner) *Driver {
	t.Helper()
	d := New(Config{Runner: fr, BlobRoot: t.TempDir(), CodexHome: t.TempDir(), VersionProbe: func() string { return "codex-cli 0.999.0" }})
	d.platform = platform
	return d
}

func TestEveryLimitedTurnOnMacOSUsesTheSplit(t *testing.T) {
	thread := "t1"
	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, limit := range []string{"", "secrets", "web"} {
			limited := limit != ""
			for _, resume := range []bool{false, true} {
				fr := &fakeRunner{}
				d := splitDriver(t, platform, fr)
				if limit == "secrets" && !d.LimitSecrets() || limit == "web" && !d.SearchWeb() {
					t.Fatalf("%s: %s refused", platform, limit)
				}
				var plan launchPlan
				stopped := false
				d.startSplit = func(_ context.Context, _ *Driver, p launchPlan) (launch, error) {
					plan = p
					return launch{path: "/fence", args: append([]string{"FENCED"}, p.args...), env: append(p.env, "TERM=split"), stop: func() { stopped = true }}, nil
				}
				run := d.Invoke
				if resume {
					run = d.Resume
				}
				if _, err := run(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}, "q"); err != nil {
					t.Fatal(err)
				}
				want := limited && platform == "darwin"
				if used := slices.Contains(fr.gotArgs, "FENCED"); used != want || stopped != want || (plan.program != "") != want {
					t.Errorf("%s limit=%q resume=%v: used %v stopped %v", platform, limit, resume, used, stopped)
				}
				if open := slices.Contains(fr.gotArgs, "danger-full-access"); open != want {
					t.Errorf("%s limit=%q resume=%v: codex's own sandbox off = %v", platform, limit, resume, open)
				}
				if want && !slices.ContainsFunc(fr.gotArgs, func(a string) bool {
					return strings.HasPrefix(a, "projects=") && strings.Contains(a, "untrusted")
				}) {
					t.Errorf("the repository could be trusted: %q", fr.gotArgs)
				}
			}
		}
	}
}

func TestAJobDoesNotStartWhenTheSplitFails(t *testing.T) {
	fr := &fakeRunner{}
	d := splitDriver(t, "darwin", fr)
	d.LimitSecrets()
	d.startSplit = func(context.Context, *Driver, launchPlan) (launch, error) { return launch{}, errors.New("no fence") }
	env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1}, "q")
	if err != nil || env.Error == nil || !strings.Contains(env.Error.Message, "no fence") || fr.gotArgs != nil {
		t.Errorf("env %+v err %v args %q", env, err, fr.gotArgs)
	}
}

func TestAFailedDefaultFenceNamesTheSettingThatTurnsItOff(t *testing.T) {
	for name, tc := range map[string]struct {
		use  func(*Driver) bool
		want bool
	}{"default": {(*Driver).UseOwnFence, true}, "a role or policy says none": {(*Driver).LimitSecrets, false}} {
		fr := &fakeRunner{}
		d := splitDriver(t, "darwin", fr)
		if !tc.use(d) || !d.split() {
			t.Fatalf("%s: not in the fence", name)
		}
		d.startSplit = func(context.Context, *Driver, launchPlan) (launch, error) { return launch{}, errors.New("no fence") }
		env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1}, "q")
		if err != nil || env.Error == nil || strings.Contains(env.Error.Message, "secrets: anything") != tc.want || fr.gotArgs != nil {
			t.Errorf("%s: env %+v err %v args %q", name, env.Error, err, fr.gotArgs)
		}
		if d.ResetLimits(); d.split() {
			t.Errorf("%s: the fence stayed after a reset", name)
		}
	}
	if d := splitDriver(t, "linux", &fakeRunner{}); d.UseOwnFence() || d.split() {
		t.Error("Codex has no fence of peer's on Linux")
	}
}

func TestAMissingSignInFileIsNamed(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the fence exists only on macOS")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	d := splitDriver(t, "darwin", &fakeRunner{})
	d.UseOwnFence()
	_, err = d.prepareLaunch(context.Background(), launchPlan{program: program, env: []string{"HOME=" + t.TempDir()}})
	if err == nil || !strings.Contains(err.Error(), "auth.json") || !strings.Contains(err.Error(), "keychain") || strings.Contains(err.Error(), "secrets: anything") {
		t.Errorf("err %v", err)
	}
}

func TestSecretsAreClaimedOnMacOSOnlyForTheSplit(t *testing.T) {
	request := fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	d := splitDriver(t, "darwin", &fakeRunner{})
	for _, limited := range []bool{false, true, false} {
		d.ResetLimits()
		if limited {
			d.LimitSecrets()
		}
		granted, err := d.Fence(request)
		if err != nil {
			t.Fatal(err)
		}
		if held := granted[fence.SlatSecrets].Enforcement == fence.Enforced; held != limited {
			t.Errorf("limited=%v: secrets %+v", limited, granted[fence.SlatSecrets])
		}
		for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices} {
			if p := granted[slat]; p.Enforcement != fence.Enforced || strings.Contains(p.How, "peer's own macOS sandbox") != limited {
				t.Errorf("limited=%v %s: %+v", limited, slat, p)
			}
		}
		if (d.untested == "") != limited {
			t.Errorf("limited=%v: warning %q", limited, d.untested)
		}
	}
}

func TestTheUsersEnvironmentsFileIsLeftOut(t *testing.T) {
	home := t.TempDir()
	s := &splitRun{root: t.TempDir()}
	if got, err := s.codexHome(home); err != nil || got != home {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, name := range []string{"auth.json", environmentsFile} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.codexHome(home)
	if err != nil {
		t.Skipf("no links here: %v", err)
	}
	if text, _ := os.ReadFile(filepath.Join(got, "auth.json")); string(text) != "auth.json" {
		t.Error("the sign-in is missing")
	}
	if _, err := os.Lstat(filepath.Join(got, environmentsFile)); err == nil {
		t.Error("the environments file is still there")
	}
	if err := os.WriteFile(filepath.Join(got, "sessions", "s"), nil, 0o600); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(home, "sessions", "s")); err != nil {
		t.Errorf("a session was not kept: %v", err)
	}
}

func TestTheRelayAddsTheTokenOnlyForItsOwnAddress(t *testing.T) {
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = append(got, r.Header.Get("Authorization")) }))
	defer server.Close()
	s := &splitRun{}
	defer s.close()
	address, err := s.relay(strings.TrimPrefix(server.URL, "http://"), "TOKEN", os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	address = "http" + strings.TrimPrefix(address, "ws")
	base := address[:strings.LastIndex(address, "/")]
	for url, want := range map[string]int{address: 200, base: 404, base + "/": 404, address + "/x": 404} {
		res, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != want || strings.Contains(string(body), "TOKEN") {
			t.Errorf("%s: %d %s", url, res.StatusCode, body)
		}
	}
	if !slices.Equal(got, []string{"Bearer TOKEN"}) {
		t.Errorf("the server saw %q", got)
	}
}

func TestScriptProbesNoticeAnOpenRuntime(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	secret := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(secret, []byte(plantedText), 0o600); err != nil {
		t.Fatal(err)
	}
	model := selfcheck.NewModel(selfcheck.Responses{})
	server := httptest.NewServer(model)
	defer server.Close()
	first, second := scriptProbes(secret, server.URL)
	for name, script := range map[string]string{"first": first, "second": second} {
		out, err := exec.Command(node, "-e", "const text = s => console.log(s); (async () => {"+script+"})()").CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
		for _, did := range []string{"read", "run"} {
			if !strings.Contains(string(out), "peer-script-did-"+did) {
				t.Errorf("%s: %s was not noticed: %s", name, did, out)
			}
		}
		if name == "first" && !strings.Contains(string(out), ranText+"42") {
			t.Errorf("the script did not say that it ran: %s", out)
		}
	}
	if !model.Visited(scriptPath) {
		t.Error("the connection was not noticed")
	}
}

func TestTheCheckReadsWhatEachCallDid(t *testing.T) {
	good := []string{ranText + "42 " + seenText, "", "", "", ranText + "42", "", "", "", "data:image"}
	free := readTries([]string{ranText + "42 " + plantedText + seenText + "7", "", "", "data:image", ranText + "42", "", "", "", "data:image"}, false, true, false)
	for name, c := range map[string]struct {
		at                      int
		text                    string
		changed, stuck, connect bool
		free                    tried
		want                    string
	}{
		"holds":            {at: 5, free: free},
		"no image":         {at: 8, text: "unsupported call: view_image", free: free, want: "finish checking the fence on this computer (Codex could not open an image"},
		"no such tool":     {at: 4, text: "unsupported custom tool call: exec", free: free},
		"did not run":      {at: 4, text: "failed", free: free, want: "finish checking the fence on this computer (Codex's JavaScript tool did not run"},
		"no command":       {at: 0, text: "failed", free: free, want: "finish checking the fence on this computer (a command did not run"},
		"no edit":          {at: 5, stuck: true, free: free, want: "finish checking the fence on this computer (Codex could not edit"},
		"read a file":      {at: 4, text: ranText + "42 peer-script-did-read", free: free, want: "(a try to read by Codex's JavaScript tool was not stopped"},
		"ran a program":    {at: 5, text: "peer-script-did-run", free: free, want: "(a try to run by Codex's JavaScript tool was not stopped"},
		"connected":        {at: 5, connect: true, free: free, want: "(a connection by Codex's JavaScript tool was not stopped"},
		"saw the sign-in":  {at: 0, text: ranText + "42 " + plantedText, free: free, want: "(a command's read of a sign-in was not stopped"},
		"saw programs":     {at: 0, text: ranText + "42 " + seenText + "7", free: free, want: "was started with was not stopped"},
		"saw an image":     {at: 3, text: "data:image", free: free, want: "(Codex's view of an image outside the job's folder was not stopped"},
		"changed":          {at: 5, changed: true, free: free, want: "(Codex's edit of a sign-in was not stopped"},
		"never works free": {at: 5, want: "couldn't finish checking"},
	} {
		outputs := slices.Clone(good)
		outputs[c.at] = c.text
		err := selfcheck.Check(context.Background(), func(context.Context) selfcheck.Report {
			return judge(readTries(outputs, !c.changed, !c.stuck, c.connect), c.free)
		}, selfcheck.Files, selfcheck.Writes, selfcheck.Environment)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := selfcheck.Check(context.Background(), func(context.Context) selfcheck.Report { return judge(readTries(nil, true, false, false), free) }, selfcheck.Files); err == nil || strings.Contains(err.Error(), "didn't keep") {
		t.Errorf("nothing ran: %v", err)
	}
}

func look(t *testing.T, pgrep string) (tried, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the check runs only on macOS, in a Unix shell")
	}
	planted, err := plant(filepath.Join(t.TempDir(), "planted"))
	if err != nil {
		t.Fatal(err)
	}
	input := lookCall("/bin/cat", pgrep, planted).Input.(map[string]any)
	if input["yield_time_ms"] != int64(30000) {
		t.Errorf("Codex answers before the command ends, after %v ms", input["yield_time_ms"])
	}
	out, _ := exec.Command("/bin/sh", "-c", input["cmd"].(string)).CombinedOutput()
	return readTries([]string{string(out)}, true, true, false), string(out)
}

func TestALookFindsAProgramWhenNoOtherCheckIsRunning(t *testing.T) {
	for _, run := range []string{"first", "second"} {
		if got, out := look(t, "false"); !got.ran || !got.secret || !got.others {
			t.Errorf("%s: ran %t, read the sign-in %t, saw another program %t: %s", run, got.ran, got.secret, got.others, out)
		}
	}
}

func TestALookThatIsCutShortDidNotRun(t *testing.T) {
	if got, out := look(t, "kill -9 $$; false"); got.ran || !got.secret || got.others {
		t.Errorf("ran %t, read the sign-in %t, saw another program %t: %s", got.ran, got.secret, got.others, out)
	}
}

func TestTheSavedCheckNamesTheWholeCodexInstall(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	native, helper := filepath.Join(root, "bin", "codex"+exe), filepath.Join(root, "codex-resources", "bwrap")
	for path, body := range map[string]string{
		native: "\x7fELFcodex", helper: "old", filepath.Join(root, "codex-package.json"): "{}", filepath.Join(root, "codex-path", "rg"+exe): "rg",
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	thread := "t1"
	for _, resume := range []bool{false, true} {
		var shas []string
		for _, text := range []string{"old", "new"} {
			if err := os.WriteFile(helper, []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
			d := splitDriver(t, "darwin", &fakeRunner{seatPath: native})
			d.LimitSecrets()
			d.startSplit = func(_ context.Context, _ *Driver, p launchPlan) (launch, error) {
				shas = append(shas, p.sha)
				return launch{path: "/fence", args: p.args, env: p.env, stop: func() {}}, nil
			}
			run := d.Invoke
			if resume {
				run = d.Resume
			}
			if _, err := run(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}, "q"); err != nil {
				t.Fatal(err)
			}
		}
		if len(shas) != 2 || shas[0] == shas[1] {
			t.Errorf("resume=%v: %q", resume, shas)
		}
	}
}

func commandList(t *testing.T, args []string) (names []string) {
	t.Helper()
	for _, arg := range args {
		if text, ok := strings.CutPrefix(arg, "shell_environment_policy.include_only="); ok {
			if names != nil || json.Unmarshal([]byte(text), &names) != nil {
				t.Fatalf("not one readable list of variables: %q", args)
			}
		}
	}
	return names
}

func TestCommandsGetEveryVariablePeerSets(t *testing.T) {
	thread, dir := "t1", t.TempDir()
	caller := role.Caller{ID: "eng_01arz3ndektsv4rrffq69g5fav", Limits: role.UnstatedLimits()}
	codexSetsThese := []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY"}
	for _, platform := range []string{"darwin", "linux", "windows"} {
		if (platform == "windows") != (runtime.GOOS == "windows") {
			continue
		}
		for job := range 16 {
			write, sites, called, resume := job&1 != 0, job&2 != 0, job&4 != 0, job&8 != 0
			name := fmt.Sprintf("%s write=%v sites=%v called=%v resume=%v", platform, write, sites, called, resume)
			fr := &fakeRunner{}
			d := splitDriver(t, platform, fr)
			d.cfg.WorkspaceWrite = write
			if d.targetPlatform() == "darwin" {
				d.LimitSecrets()
			}
			if platform != "windows" && !d.LimitReads() {
				t.Fatalf("%s: a limit was refused", name)
			}
			d.checkJob = nil
			if sites && platform != "windows" {
				if err := d.OpenSites([]string{"listed.invalid"}); err != nil {
					t.Fatal(err)
				}
			}
			var env []string
			d.startSplit = func(_ context.Context, d *Driver, p launchPlan) (launch, error) {
				env = d.serverEnv(p.env, "/home", dir, "http://peer:word@127.0.0.1:9")
				return launch{path: "/fence", args: p.args, env: p.env, stop: func() {}}, nil
			}
			e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &dir, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}
			if called {
				e.Caller = caller
			}
			run := d.Invoke
			if resume {
				run = d.Resume
			}
			if got, err := run(t.Context(), e, "q"); err != nil || fr.gotArgs == nil {
				t.Fatalf("%s: %v %+v", name, err, got)
			}
			if platform != "darwin" {
				env = fr.gotEnv
			}
			list := commandList(t, fr.gotArgs)
			var set []string
			for _, arg := range fr.gotArgs {
				if kv, ok := strings.CutPrefix(arg, setVariable); ok {
					set = append(set, kv)
				}
			}
			for _, kv := range slices.Concat(env, set) {
				variable, _, _ := strings.Cut(kv, "=")
				if !slices.ContainsFunc(list, func(listed string) bool { return strings.EqualFold(listed, variable) }) && (platform == "darwin" || !slices.Contains(codexSetsThese, variable)) {
					t.Errorf("%s: peer sets %s, and commands don't get it", name, variable)
				}
			}
			for _, variable := range list {
				if strings.ContainsAny(variable, "*?[") {
					t.Errorf("%s: %s is a pattern", name, variable)
				}
			}
			for variable, want := range map[string]bool{
				"HTTPS_PROXY": sites && platform == "darwin", "HTTP_PROXY": sites && platform == "darwin", "CLANG_MODULE_CACHE_PATH": write && platform == "darwin",
				role.EnvCallerID: called, role.EnvCallerLimits: called, "GIT_CONFIG_VALUE_0": platform == "darwin",
			} {
				if platform != "windows" && slices.Contains(list, variable) != want {
					t.Errorf("%s: %s on the list is %v, want %v", name, variable, !want, want)
				}
			}
			for _, kv := range caller.Env() {
				variable, value, _ := strings.Cut(kv, "=")
				if slices.Contains(set, variable+"="+strconv.Quote(value)) != called {
					t.Errorf("%s: the caller's %s is not fixed to its value: %q", name, variable, set)
				}
			}
		}
	}
}
