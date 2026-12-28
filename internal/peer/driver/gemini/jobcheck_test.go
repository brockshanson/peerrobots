package gemini

import (
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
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
	if slices.Contains(plain.fullLimits(), selfcheck.Network) != (runtime.GOOS == "linux") || slices.Contains(plain.fullLimits(), selfcheck.Services) != (runtime.GOOS == "linux") {
		t.Errorf("the check covers %q", plain.fullLimits())
	}
	if !slices.Contains((&Driver{viewLimit: true}).fullLimits(), selfcheck.Files) {
		t.Error("a read limit is not checked")
	}
}
