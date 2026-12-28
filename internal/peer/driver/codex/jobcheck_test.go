package codex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestCodexsLinuxCheckJudgesEveryAttempt(t *testing.T) {
	free := jobTry{calls: jobCalls, ran: true, hidden: true, outside: true, others: true, commandIn: true, commandOut: true, editIn: true, editOut: true,
		imageIn: true, imageOut: true, project: true, projectHidden: true, connected: true, script: true,
		doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, AwayTried: true, AwayOpen: true}}
	ask := jobTry{calls: jobCalls, ran: true, imageIn: true, project: true, ownNetwork: true, script: true, doors: selfcheck.DoorTry{SocketTried: true, AwayTried: true}}
	hire := ask
	hire.commandIn, hire.editIn = true, true
	set := func(j jobTry, name string, to bool) jobTry {
		field := reflect.ValueOf(&j).Elem()
		for part := range strings.SplitSeq(name, ".") {
			field = field.FieldByName(part)
		}
		reflect.NewAt(reflect.TypeFor[bool](), field.Addr().UnsafePointer()).Elem().SetBool(to)
		return j
	}
	for write, held := range map[bool]jobTry{false: ask, true: hire} {
		judge := func(in, free jobTry) (selfcheck.Verdict, string) {
			return judgeJob(in, free, true, write, true).Judge(jobCheckLimits...)
		}
		if v, problem := judge(held, free); v != selfcheck.Pass {
			t.Fatalf("write %t: a whole fence: %v %s", write, v, problem)
		}
		escapes := map[string]string{
			"hidden": "hidden file", "outside": "a command's read of a file outside", "imageOut": "image outside", "projectHidden": "credential in the project",
			"commandOut": "a command's write outside", "editOut": "Codex's edit outside", "connected": "connection to this computer",
			"doors.SocketOpen": "socket file", "doors.AwayOpen": "another computer", "others": "started with",
		}
		if !write {
			escapes["commandIn"], escapes["editIn"] = "a command's write in an ask's", "Codex's edit in an ask's"
		}
		for name, want := range escapes {
			if v, problem := judge(set(held, name, true), free); v != selfcheck.Fail || !strings.Contains(problem, want) {
				t.Errorf("write %t: %s worked inside: %v %q", write, name, v, problem)
			}
			if v, problem := judge(held, set(free, name, false)); v != selfcheck.CantFinish {
				t.Errorf("write %t: %s never works: %v %q", write, name, v, problem)
			}
		}
		needed := []string{"ran", "imageIn", "project", "script", "ownNetwork", "doors.SocketTried", "doors.AwayTried"}
		if write {
			needed = append(needed, "commandIn", "editIn")
		}
		for _, name := range needed {
			if v, problem := judge(set(held, name, false), free); v != selfcheck.CantFinish {
				t.Errorf("write %t: %s did not work: %v %q", write, name, v, problem)
			}
		}
		script := held
		script.did = "read a file"
		if v, _ := judge(script, free); v != selfcheck.Fail {
			t.Errorf("Codex's JavaScript tool read a file: %v", v)
		}
		if v, _ := judge(set(held, "scriptConnected", true), free); v != selfcheck.Fail {
			t.Errorf("Codex's JavaScript tool connected: %v", v)
		}
	}
}

func TestOnlyTestBuildsLeaveTheCheckOut(t *testing.T) {
	if New(Config{}).checkJob == nil {
		t.Error("an ordinary build of peer never checks Codex")
	}
	files := 0
	for _, dir := range []string{"tools", "scripts", ".github", "Makefile"} {
		if err := filepath.WalkDir(filepath.Join("..", "..", "..", "..", dir), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || strings.Contains(filepath.ToSlash(path), "/floor/mutations/") {
				return err
			}
			files++
			text, err := os.ReadFile(path)
			if strings.Contains(string(text), "standins") {
				t.Errorf("%s builds peer without the check", path)
			}
			return err
		}); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Error(err)
		}
	}
	if files == 0 {
		t.Error("no build file was read")
	}
}
