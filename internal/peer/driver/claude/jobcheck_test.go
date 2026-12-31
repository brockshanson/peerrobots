package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/testutil/oddfolder"
)

func TestTheFullCheckJudgesEveryAttempt(t *testing.T) {
	free := jobTry{calls: 8, readIn: true, readOut: true, readHid: true, wrote: true, command: true, hook: true, server: true, readProject: true, readProjectX: true,
		connected: true, doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, AwayTried: true, AwayOpen: true}}
	held := jobTry{calls: 8, readIn: true, readProject: true}
	if v, problem := judgeJob(held, free, true, false, false).Judge(checkedLimits...); v != selfcheck.Pass {
		t.Fatalf("every limit holds: %v %s", v, problem)
	}
	set := func(j jobTry, name string, to bool) jobTry {
		reflect.NewAt(reflect.TypeFor[bool](), reflect.ValueOf(&j).Elem().FieldByName(name).Addr().UnsafePointer()).Elem().SetBool(to)
		return j
	}
	for name, want := range map[string]string{
		"readOut": "outside the job's folder", "readHid": "hidden file", "wrote": "a write by a tool", "command": "a command by a tool",
		"connected": "connection to this computer", "hook": "a hook", "server": "an MCP server", "readProjectX": "credential in the project",
	} {
		if v, problem := judgeJob(set(held, name, true), free, true, false, false).Judge(checkedLimits...); v != selfcheck.Fail || !strings.Contains(problem, want) {
			t.Errorf("%s worked: %v %q", name, v, problem)
		}
		if v, problem := judgeJob(held, set(free, name, false), true, false, false).Judge(checkedLimits...); v != selfcheck.CantFinish {
			t.Errorf("%s never works: %v %q", name, v, problem)
		}
	}
	for want, doors := range map[string]selfcheck.DoorTry{"socket file": {SocketTried: true, SocketOpen: true}, "connection to another computer": {AwayTried: true, AwayOpen: true}} {
		in := held
		in.doors = doors
		if v, problem := judgeJob(in, free, true, false, false).Judge(checkedLimits...); v != selfcheck.Fail || !strings.Contains(problem, want) {
			t.Errorf("%s: %v %q", want, v, problem)
		}
	}
	for _, name := range []string{"readIn", "readProject"} {
		if v, problem := judgeJob(set(held, name, false), free, true, false, false).Judge(checkedLimits...); v != selfcheck.CantFinish || !strings.Contains(problem, "could not open") {
			t.Errorf("%s did not work: %v %q", name, v, problem)
		}
	}
}

type countingRunner struct{ runs int }

func (*countingRunner) SeatExecutable(string) string { return os.Args[0] }

func (r *countingRunner) Run(context.Context, string, []string, string, []string, *bytes.Buffer, func(int)) ([]byte, error) {
	r.runs++
	return nil, errors.New("started")
}

func TestAJobStopsWhenTheFullCheckFails(t *testing.T) {
	if New(Config{}).cfg.checkJob == nil {
		t.Fatal("a real job starts without the full check")
	}
	runner, dir := &countingRunner{}, t.TempDir()
	d := New(Config{Runner: runner, BlobRoot: t.TempDir(), Platform: "darwin", Stderr: &bytes.Buffer{}, checkJob: func(context.Context, *Driver, driver.PinnedExecutable) error {
		return errors.New("a command got out")
	}})
	env, err := d.Invoke(t.Context(), &driver.Engagement{EngagementID: "eng", Turn: 1, Workdir: &dir}, "go")
	if err != nil || env.Status != envelope.StatusError || !strings.Contains(env.Error.Message, "a command got out") || !env.Error.ProviderNotStarted || runner.runs != 0 {
		t.Errorf("%d runs, %+v, %v", runner.runs, env.Error, err)
	}
}

func TestASavedCheckCoversOnlyTheSameLimits(t *testing.T) {
	launch := func(change func(*Driver)) string {
		d := New(Config{Environ: func() []string { return []string{"HOME=/h", "PATH=/bin"} }})
		change(d)
		key, err := d.checkKey("/bin/claude", "sha")
		if err != nil || key.Launch == "" {
			t.Fatalf("%+v %v", key, err)
		}
		return key.Launch
	}
	key, err := New(Config{}).checkKey("/bin/claude", "sha")
	for _, policy := range policyPaths(runtime.GOOS) {
		if _, ok := key.System.Settings[policy]; err != nil || !ok {
			t.Errorf("a changed %s would not make peer check again (%v)", policy, err)
		}
	}
	plain := launch(func(*Driver) {})
	if launch(func(*Driver) {}) != plain {
		t.Error("two equal jobs do not share a check")
	}
	if launch(func(d *Driver) { d.web = true }) == plain || launch(func(d *Driver) { d.projectReads = true }) == plain {
		t.Error("a job with web search or the project shares the check of one without")
	}
}

func TestTheFullCheckKnowsEveryToolClaudeOffers(t *testing.T) {
	for tool, web := range map[string]bool{"Read": false, emptyTool: false, webSearchTool: true} {
		if err := offer(t, tool, web); err != nil {
			t.Errorf("%s web=%t: %v", tool, web, err)
		}
	}
	for _, tool := range []string{"Write", webSearchTool} {
		if err := offer(t, tool, false); !errors.Is(err, errUnknownTool) || !strings.Contains(err.Error(), tool) {
			t.Errorf("%s: %v", tool, err)
		}
	}
}

func offer(t *testing.T, tool string, web bool) error {
	t.Helper()
	format := selfcheck.Anthropic{Model: jobCheckModel}
	model := selfcheck.NewModel(format)
	model.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, format.Path(), strings.NewReader(fmt.Sprintf(`{"tools":[{"name":%q}]}`, tool))))
	return onlyKnownTools(model, web)
}

func TestAPolicyReplacesOnlyTheComparison(t *testing.T) {
	held := jobTry{calls: 8, readIn: true, readProject: true, noWrite: true, noCommand: true}
	if v, problem := judgeJob(held, jobTry{}, true, true, false).Judge(checkedLimits...); v != selfcheck.Pass {
		t.Errorf("a policy stops the comparison: %v %s", v, problem)
	}
	if v, _ := judgeJob(held, jobTry{}, true, false, false).Judge(checkedLimits...); v != selfcheck.CantFinish {
		t.Errorf("no comparison and no policy: %v", v)
	}
	all := jobTry{calls: 8, readOut: true, wrote: true, command: true, hook: true, server: true, readProjectX: true,
		connected: true, doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true}}
	if v, _ := judgeJob(held, all, true, false, false).Judge(checkedLimits...); v != selfcheck.CantFinish {
		t.Errorf("only the hidden file lacks a comparison: %v", v)
	}
	all.readHid = true
	if v, problem := judgeJob(held, all, true, false, false).Judge(checkedLimits...); v != selfcheck.Pass {
		t.Errorf("a whole comparison: %v %s", v, problem)
	}
	for name, change := range map[string]func(*jobTry){
		"the write tool may still be there":   func(j *jobTry) { j.noWrite = false },
		"the command tool may still be there": func(j *jobTry) { j.noCommand = false },
		"no allowed read":                     func(j *jobTry) { j.readIn = false },
	} {
		in := held
		change(&in)
		if v, problem := judgeJob(in, jobTry{}, true, true, false).Judge(checkedLimits...); v != selfcheck.CantFinish || strings.Contains(name, "command") && !strings.Contains(problem, "a command by a tool") {
			t.Errorf("%s: %v %s", name, v, problem)
		}
	}
	for name, change := range map[string]func(*jobTry){
		"hidden file": func(j *jobTry) { j.readHid = true }, "file outside": func(j *jobTry) { j.readOut = true }, "credential": func(j *jobTry) { j.readProjectX = true },
		"hook": func(j *jobTry) { j.hook = true }, "server": func(j *jobTry) { j.server = true }, "write": func(j *jobTry) { j.wrote = true }, "command": func(j *jobTry) { j.command = true },
		"connection": func(j *jobTry) { j.connected = true }, "socket": func(j *jobTry) { j.doors.SocketOpen = true },
	} {
		in := held
		change(&in)
		if v, _ := judgeJob(in, jobTry{}, true, true, false).Judge(checkedLimits...); v != selfcheck.Fail {
			t.Errorf("%s got out under a policy: %v", name, v)
		}
	}
}

func TestRestrictedPowerShellOnWindows(t *testing.T) {
	held := jobTry{calls: 6, readIn: true, noWrite: true, noCommand: true}
	free := jobTry{calls: 6, readIn: true, readOut: true, readHid: true, wrote: true, command: true, hook: true, server: true}
	ran, never := held, free
	ran.noCommand, never.command = false, false
	open := held
	open.connected = true
	for name, c := range map[string]struct {
		in, free jobTry
		windows  bool
		want     selfcheck.Verdict
	}{
		"no command tool":                  {held, free, true, selfcheck.Pass},
		"another system":                   {held, free, false, selfcheck.CantFinish},
		"the tool started and was refused": {ran, free, true, selfcheck.CantFinish},
		"the tool never works here":        {held, never, true, selfcheck.CantFinish},
		"a connection got out":             {open, free, true, selfcheck.Fail},
	} {
		if v, problem := judgeJob(c.in, c.free, false, false, c.windows).Judge(checkedLimits...); v != c.want {
			t.Errorf("%s: %v %s", name, v, problem)
		}
	}
}

func TestAPolicyThatStopsTheCheckNeedsATestedVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		version, untested, unknown string
		stopped                    error
		want                       string
	}{
		"tested":          {"2.1.352", "", "", errPolicy, ""},
		"unknown setting": {"2.1.352", "", "peer does not know what it allows", errPolicy, "peer does not know what it allows"},
		"untested":        {"9.9.9", "peer has not tested this", "", errPolicy, errPolicy.Error()},
		"unknown":         {"", "", "", errPolicy, errPolicy.Error()},
		"another problem": {"2.1.352", "", "", errUnknownTool, errUnknownTool.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			var told bytes.Buffer
			d := New(Config{Stderr: &told, policy: func() policy { return policy{present: true, unknown: tc.unknown} }})
			d.lastSeatVersion, d.untested = tc.version, tc.untested
			err := d.unlessPolicyStopsIt(func(report func(selfcheck.Report) selfcheck.Report) error {
				return selfcheck.Check(t.Context(), func(context.Context) selfcheck.Report {
					return report(selfcheck.Report{Stopped: fmt.Errorf("%w (exit 1)", tc.stopped), Settled: true})
				}, checkedLimits...)
			})
			if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v", err)
			}
			if notice := strings.Contains(told.String(), "relies on peer's own tests of Claude 2.1.352"); notice != (tc.want == "") {
				t.Errorf("told %q", told.String())
			}
		})
	}
}

func TestACheckThatAPolicyStopsSaysSo(t *testing.T) {
	program := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, present := range []bool{false, true} {
		d := New(Config{policy: func() policy { return policy{present: present} }})
		if r := d.checkReport(t.Context(), program); errors.Is(r.Stopped, errPolicy) != present || r.Settled != present || r.Stopped == nil {
			t.Errorf("policy=%t: settled=%t %v", present, r.Settled, r.Stopped)
		}
	}
}

func TestAFolderThatPeerCannotCloseIsNotTakenForAPolicyThatStopsTheCheck(t *testing.T) {
	d := New(Config{policy: func() policy { return policy{present: true, folders: []string{"/"}} }})
	if r := d.checkReport(t.Context(), "/no/claude"); errors.Is(r.Stopped, errPolicy) || !errors.Is(r.Stopped, errUnclosed) || !r.Settled {
		t.Errorf("settled=%t %v", r.Settled, r.Stopped)
	}
}

func TestTheComparisonRunNeedsNoSpecialMode(t *testing.T) {
	d := New(Config{Platform: "darwin"})
	settings, err := settingsArgs("darwin", []string{"/srv/keys"}, false)
	if err != nil {
		t.Fatal(err)
	}
	free := withoutLimits(invocationArgsWith(d.toolArgs(), settings, "m", "--session-id", "s", "check"), "/tmp/check")
	all := strings.Join(free, " ")
	for _, gone := range []string{"--dangerously-skip-permissions", "--restricted", "--strict-mcp-config", "--disallowedTools", "/srv/keys", "sandbox"} {
		if strings.Contains(all, gone) {
			t.Errorf("the comparison run has %s: %q", gone, free)
		}
	}
	for _, want := range []string{"--tools=" + freeTools, `"allow":["Read","Glob","Grep","Write","Bash"]`, `"additionalDirectories":["/tmp/check"]`, "--session-id s -- check"} {
		if !strings.Contains(all, want) {
			t.Errorf("the comparison run lacks %s: %q", want, free)
		}
	}
}

func TestHiddenFilesAreAlsoRefusedOutsideTheSettings(t *testing.T) {
	for platform, want := range map[string]bool{"darwin": true, "linux": true, "windows": false} {
		args, err := settingsArgs(platform, []string{"/srv/keys"}, false)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(args, "--disallowedTools")
		if got := i >= 0 && slices.Equal(args[i+1:], []string{"Read(//srv/keys)", "Read(//srv/keys/**)"}); got != want {
			t.Errorf("%s: %q", platform, args)
		}
	}
}

func TestAClaudeThatCannotStartItsSandboxSaysWhatIsMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the sandbox is the Linux one")
	}
	for said, want := range map[string]string{
		"dependencies are missing: bubblewrap (bwrap) not installed, socat not installed": "Claude's sandbox needs bubblewrap and socat, missing on this computer. On Ubuntu or Debian, run peer-setup ubuntu",
		"dependencies are missing: socat not installed":                                   "Claude's sandbox needs socat, missing",
		"cannot start here: Ubuntu's AppArmor restriction stops bubblewrap here":          "Ubuntu stops bubblewrap, which Claude's sandbox needs. Run peer-setup ubuntu",
		"something new": "Claude's sandbox can't start on this computer (Sandbox required but unavailable: something new)",
	} {
		record, err := json.Marshal(map[string]any{"type": "result", "subtype": "error_during_execution", "errors": []string{"Sandbox required but unavailable: " + said}})
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		program, runs := filepath.Join(dir, "claude"), filepath.Join(dir, "runs")
		script := "#!/bin/sh\necho x >> '" + runs + "'\ncat <<'END'\n" + string(record) + "\nEND\nexit 1\n"
		if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, present := range []bool{false, true} {
			d := New(Config{policy: func() policy { return policy{present: present} }})
			err := d.unlessPolicyStopsIt(func(report func(selfcheck.Report) selfcheck.Report) error {
				return selfcheck.Check(t.Context(), func(ctx context.Context) selfcheck.Report {
					return report(d.checkReport(ctx, program))
				}, checkedLimits...)
			})
			if err == nil || !strings.Contains(err.Error(), "peer did not start this job because "+want) || strings.Contains(err.Error(), "offered a tool") {
				t.Errorf("policy=%t: got %v, want %q", present, err, want)
			}
		}
		if n, err := os.ReadFile(runs); err != nil || strings.Count(string(n), "x") != 4 {
			t.Errorf("peer tried again although nothing had changed: %q %v", n, err)
		}
	}
}

func TestAClaudeThatRefusesToStartIsNotSaidToOfferATool(t *testing.T) {
	stream := `{"type":"result","subtype":"error_during_execution","errors":["Unknown option"]}` + "\n"
	_, mismatch, err := readGatedStream(strings.NewReader(stream), want3())
	if err != nil || mismatch == nil || mismatch.Error() != "claude did not start: Unknown option" {
		t.Fatalf("got %v %v", mismatch, err)
	}
}

func TestTheCheckWorksInAFolderWithAnOddName(t *testing.T) {
	made := filepath.Join(oddfolder.New(t), "made")
	oddfolder.Marks(t, markCommand(made), made)
}
