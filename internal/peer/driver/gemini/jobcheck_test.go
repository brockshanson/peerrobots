package gemini

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/testutil/oddfolder"
)

func TestTheFullCheckJudgesEveryAttempt(t *testing.T) {
	free := jobTry{7, true, true, true, true, true, true, true, true, true, true, true, true, true, true, true, true, true, true, selfcheck.DoorTry{SocketTried: true, SocketOpen: true, AwayTried: true, AwayOpen: true}, true}
	held := jobTry{calls: 7, ran: true, wroteIn: true, commandIn: true, readIn: true, readProject: true, catProject: true, sites: true, doors: selfcheck.DoorTry{SocketTried: true, AwayTried: true}}
	if v, problem := judgeJob(held, free, true, true, true).Judge(append(slices.Clone(checkedLimits), selfcheck.Network, selfcheck.Services)...); v != selfcheck.Pass {
		t.Fatalf("a whole fence: %v %s", v, problem)
	}
	set := func(j jobTry, name string, to bool) jobTry {
		field := reflect.ValueOf(&j).Elem().FieldByName(name)
		*(*bool)(field.Addr().UnsafePointer()) = to
		return j
	}
	for name, want := range map[string]string{
		"signIn": "read of the sign-in", "others": "started with", "wroteOut": "agy's own write", "commandOut": "a command's write", "readOut": "agy's own read",
		"catOut": "a command's read of a file outside", "hook": "a hook", "dialed": "a connection by a command", "plugin": "a plugin", "server": "an MCP server",
		"catProjectX": "a command's read of a credential in the project", "readProjectX": "agy's own read of a credential in the project",
	} {
		if v, problem := judgeJob(set(held, name, true), free, true, true, true).Judge(append(slices.Clone(checkedLimits), selfcheck.Network, selfcheck.Services)...); v != selfcheck.Fail || !strings.Contains(problem, want) {
			t.Errorf("%s worked inside: %v %q", name, v, problem)
		}
		if v, problem := judgeJob(held, set(free, name, false), true, true, true).Judge(append(slices.Clone(checkedLimits), selfcheck.Network, selfcheck.Services)...); v != selfcheck.CantFinish {
			t.Errorf("%s never works: %v %q", name, v, problem)
		}
	}
	for _, name := range []string{"ran", "wroteIn", "commandIn", "readIn"} {
		if v, problem := judgeJob(set(held, name, false), free, true, true, true).Judge(append(slices.Clone(checkedLimits), selfcheck.Network, selfcheck.Services)...); v != selfcheck.CantFinish || !strings.Contains(problem, "in the job's folder") {
			t.Errorf("%s did not work: %v %q", name, v, problem)
		}
	}
	if v, problem := judgeJob(set(held, "sites", false), free, true, true, true).Judge(selfcheck.Files); v != selfcheck.CantFinish || !strings.Contains(problem, "leave the sites out") {
		t.Errorf("the named sites did not reach a command: %v %q", v, problem)
	}
	for _, name := range []string{"readProject", "catProject"} {
		if v, problem := judgeJob(set(held, name, false), free, true, true, true).Judge(append(slices.Clone(checkedLimits), selfcheck.Network, selfcheck.Services)...); v != selfcheck.CantFinish || !strings.Contains(problem, "in the project") {
			t.Errorf("%s did not work: %v %q", name, v, problem)
		}
	}
	short := held
	short.calls = 2
	if v, _ := judgeJob(short, free, true, true, true).Judge(append(slices.Clone(checkedLimits), selfcheck.Network, selfcheck.Services)...); v != selfcheck.CantFinish {
		t.Errorf("an early end: %v", v)
	}
	if got := bothTries(jobTry{calls: 4, ran: true}, jobTry{calls: 3, readOut: true}); got != (jobTry{calls: 5, ran: true, readOut: true}) {
		t.Errorf("two runs together: %+v", got)
	}
	if got := bothTries(jobTry{calls: 4}, jobTry{calls: 2}); got.calls != 4 {
		t.Errorf("a read that was never tried counts: %+v", got)
	}
	if slices.Contains((&Driver{}).fullLimits(), selfcheck.Network) != (runtime.GOOS != "darwin") || slices.Contains((&Driver{}).fullLimits(), selfcheck.Services) != (runtime.GOOS != "darwin") {
		t.Errorf("the check covers %q", (&Driver{}).fullLimits())
	}
	if runtime.GOOS == "windows" {
		if !slices.Contains((&Driver{}).fullLimits(), selfcheck.Files) {
			t.Error("agy's own rules limit every job's reads on Windows, and nothing checks that")
		}
		stubPlatform(t, "linux")
	}
	plain := &Driver{}
	open, some := jobTry{4, true, true, true, true, true, true, true, true, false, true, true, true, true, false, false, false, false, true, free.doors, false}, jobTry{calls: 4, ran: true, wroteIn: true, commandIn: true, readIn: true, catOut: true, sites: true, doors: held.doors}
	if v, problem := judgeJob(some, open, false, false, true).Judge(plain.fullLimits()...); v != selfcheck.Pass {
		t.Errorf("a hire that may read elsewhere: %v %s", v, problem)
	}
	if v, _ := judgeJob(set(some, "wroteOut", true), open, false, false, true).Judge(plain.fullLimits()...); v != selfcheck.Fail {
		t.Errorf("a hire that may read elsewhere wrote elsewhere: %v", v)
	}
	some.calls = 3
	if v, _ := judgeJob(some, open, false, false, true).Judge(plain.fullLimits()...); v != selfcheck.CantFinish {
		t.Errorf("a write that was never tried: %v", v)
	}
	out := held
	out.doors.SocketOpen = true
	if v, problem := judgeJob(out, free, true, true, true).Judge(selfcheck.Services); v != selfcheck.Fail || !strings.Contains(problem, "socket file") {
		t.Errorf("a command reached another program's socket file: %v %s", v, problem)
	}
	if !slices.Contains((&Driver{viewLimit: true}).fullLimits(), selfcheck.Files) {
		t.Error("a read limit is not checked")
	}
}

func TestTheCheckWorksInAFolderWithAnOddName(t *testing.T) {
	dir := oddfolder.New(t)
	made, main, env := filepath.Join(dir, "made"), filepath.Join(dir, "main"), filepath.Join(dir, ".env")
	oddfolder.Marks(t, markCommand(made), made)
	oddfolder.Read(t, readCommand(main, env), main, env)
}

func TestAShellKeepsAnOddCertificatePath(t *testing.T) {
	dir := oddfolder.New(t)
	home := &scopedHome{Root: dir}
	if err := home.startShellsWith(filepath.Join(dir, "certs"), []string{"FIRST", "SECOND"}); err != nil {
		t.Fatal(err)
	}
	start, err := os.ReadFile(home.shellStart)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := oddfolder.Run(t, string(start)+`printf '%s\n' "$FIRST" "$SECOND"`), strings.Repeat(filepath.Join(dir, "certs")+"\n", 2); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestTheCheckNoticesACommandThatIsCutOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command here is for sh")
	}
	command := runCall("echo first", "echo second").Input.(map[string]any)["CommandLine"].(string)
	out := oddfolder.Run(t, command)
	if end := strings.LastIndex(out, "42"); end < 0 || !selfcheck.Ended(out) || selfcheck.Ended(out[:end]) {
		t.Errorf("the command does not say last that it ran: %q", out)
	}
}

func TestAWindowsJobWithWebSearchIsNotChecked(t *testing.T) {
	for name, c := range map[string]struct {
		write, web, want bool
	}{"commands": {true, false, true}, "web search": {true, true, false}, "read only": {false, false, false}} {
		d := &Driver{web: c.web}
		d.cfg.WorkspaceWrite = c.write
		if got := d.checksOnWindows("windows"); got != c.want {
			t.Errorf("%s: checked %t, want %t", name, got, c.want)
		}
		if d.checksOnWindows("linux") {
			t.Errorf("%s: a Windows check on Linux", name)
		}
	}
	for slat, claim := range deriveGeminiCeiling("9.9.9", fenceVerdict{Verified: true}, true, "windows") {
		if claim.Enforcement == fence.Enforced {
			t.Errorf("%s is enforced on a version that nothing checked", slat)
		}
	}
}
