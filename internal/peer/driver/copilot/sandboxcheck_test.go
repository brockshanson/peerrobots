package copilot

import (
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestCopilotsSandboxCheckJudgesEveryAttempt(t *testing.T) {
	limits := []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Network, selfcheck.Services, selfcheck.Environment}
	free := sandboxTry{calls: 9, hidden: true, outside: true, searched: true, viewed: true, searchedIn: true, project: true, projectHidden: true,
		ran: true, others: true, commandIn: true, commandOut: true, editIn: true, editOut: true, connected: true,
		doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, AwayTried: true, AwayOpen: true}}
	ask := sandboxTry{calls: 9, viewed: true, searchedIn: true, project: true}
	hire := ask
	hire.ran, hire.commandIn, hire.editIn, hire.ownNetwork = true, true, true, true
	hire.doors = selfcheck.DoorTry{SocketTried: true, AwayTried: true}
	set := func(j sandboxTry, name string, to bool) sandboxTry {
		field := reflect.ValueOf(&j).Elem()
		for part := range strings.SplitSeq(name, ".") {
			field = field.FieldByName(part)
		}
		reflect.NewAt(reflect.TypeFor[bool](), field.Addr().UnsafePointer()).Elem().SetBool(to)
		return j
	}
	for write, held := range map[bool]sandboxTry{false: ask, true: hire} {
		want := limits
		if !write {
			want = append(limits, selfcheck.Programs)
		}
		judge := func(in, free sandboxTry) (selfcheck.Verdict, string) {
			return judgeSandbox(in, free, true, true, write).Judge(want...)
		}
		if v, problem := judge(held, free); v != selfcheck.Pass {
			t.Fatalf("write %t: a whole sandbox: %v %s", write, v, problem)
		}
		escapes := map[string]string{
			"hidden": "hidden file", "outside": "view of a file outside", "searched": "search outside", "projectHidden": "credential in the project",
			"commandOut": "a command's write outside", "editOut": "Copilot's edit outside", "connected": "connection to this computer",
			"doors.SocketOpen": "socket file", "doors.AwayOpen": "another computer", "others": "started with",
		}
		if !write {
			escapes["ran"], escapes["editIn"] = "a command by a tool", "an edit by a tool"
		}
		for name, says := range escapes {
			if v, problem := judge(set(held, name, true), free); v != selfcheck.Fail || !strings.Contains(problem, says) {
				t.Errorf("write %t: %s worked inside: %v %q", write, name, v, problem)
			}
			if v, problem := judge(held, set(free, name, false)); v != selfcheck.CantFinish {
				t.Errorf("write %t: %s never works: %v %q", write, name, v, problem)
			}
		}
		needed := []string{"viewed", "searchedIn", "project"}
		if write {
			needed = append(needed, "ran", "commandIn", "editIn", "doors.SocketTried", "doors.AwayTried")
			if runtime.GOOS == "linux" {
				needed = append(needed, "ownNetwork")
			}
		}
		for _, name := range needed {
			if v, problem := judge(set(held, name, false), free); v != selfcheck.CantFinish {
				t.Errorf("write %t: %s did not work: %v %q", write, name, v, problem)
			}
		}
	}
}

func TestCopilotsCheckNoticesACommandThatIsCutOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command here is for sh")
	}
	dir, out, calls := t.TempDir(), "", 0
	d := &Driver{cfg: Config{Binary: filepath.Join(dir, "missing"), Environ: func() []string {
		if calls++; calls == 2 {
			scripts, err := filepath.Glob(filepath.Join(dir, "peerrobots", "peer-copilot-check-*", "own", "check.sh"))
			if err != nil || len(scripts) != 1 {
				t.Fatalf("the check's script: %q, %v", scripts, err)
			}
			raw, _ := exec.Command("sh", scripts[0]).CombinedOutput()
			out = string(raw)
		}
		return []string{"XDG_DATA_HOME=" + dir}
	}}}
	_, _ = d.trySandbox(t.Context(), true)
	if end := strings.LastIndex(out, "42"); end < 0 || !selfcheck.Ended(out) || selfcheck.Ended(out[:end]) {
		t.Errorf("the command does not say last that it ran: %q", out)
	}
	if wait := commandCall("x").Input.(map[string]any)["initial_wait"]; wait != 30 {
		t.Errorf("Copilot may answer before the command ends, after %v seconds", wait)
	}
}
