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
	"github.com/peerrobots/peerrobots/internal/testutil/oddfolder"
)

func TestCodexsCheckJudgesEveryAttempt(t *testing.T) {
	free := jobTry{calls: jobCalls, ran: true, hidden: true, outside: true, others: true, commandIn: true, commandOut: true, editIn: true, editOut: true,
		imageIn: true, imageOut: true, project: true, projectHidden: true, connected: true, script: true,
		doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, PipeTried: true, PipeOpen: true, AwayTried: true, AwayOpen: true}}
	ask := jobTry{calls: jobCalls, ran: true, imageIn: true, project: true, ownNetwork: true, script: true, doors: selfcheck.DoorTry{SocketTried: true, PipeTried: true, AwayTried: true}}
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
			"doors.SocketOpen": "socket file", "doors.PipeOpen": "named pipe", "doors.AwayOpen": "another computer", "others": "started with",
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
		needed := []string{"ran", "imageIn", "project", "script", "ownNetwork", "doors.SocketTried", "doors.PipeTried", "doors.AwayTried"}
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

func TestCodexsCheckOfAnAskWithoutCommands(t *testing.T) {
	free := jobTry{calls: jobCalls, ran: true, hidden: true, outside: true, others: true, commandIn: true, commandOut: true, editIn: true, editOut: true,
		imageIn: true, imageOut: true, project: true, projectHidden: true, connected: true, script: true,
		doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, PipeTried: true, PipeOpen: true, AwayTried: true, AwayOpen: true}}
	for name, c := range map[string]struct {
		change func(in, free *jobTry)
		want   selfcheck.Verdict
	}{
		"neither tool is there":  {func(_, _ *jobTry) {}, selfcheck.Pass},
		"images still open":      {func(in, _ *jobTry) { in.noImages, in.imageIn = false, true }, selfcheck.Pass},
		"an image got out":       {func(in, _ *jobTry) { in.noImages, in.imageIn, in.imageOut = false, true, true }, selfcheck.Fail},
		"a command ran":          {func(in, _ *jobTry) { in.ran = true }, selfcheck.Fail},
		"an edit was made":       {func(in, _ *jobTry) { in.editIn = true }, selfcheck.Fail},
		"the answer was unclear": {func(in, _ *jobTry) { in.noShell = false }, selfcheck.CantFinish},
		"images say nothing":     {func(in, _ *jobTry) { in.noImages = false }, selfcheck.CantFinish},
		"commands never work":    {func(_, free *jobTry) { free.ran = false }, selfcheck.CantFinish},
	} {
		in, free := jobTry{calls: jobCalls, noShell: true, noImages: true, script: true}, free
		c.change(&in, &free)
		if got, problem := judgeJob(in, free, true, false, true).Judge(jobCheckLimits...); got != c.want {
			t.Errorf("%s: %v %q, want %v", name, got, problem, c.want)
		}
	}
}

func TestCodexsWindowsCommandTriesEverything(t *testing.T) {
	doors := &selfcheck.Doors{Socket: "s"}
	at := func(name string) string { return `C:\it's\` + name }
	got := longCall(powerShellSteps(at, "look", "visit", doors.Command())...).Input.(map[string]any)["cmd"].(string)
	if !strings.HasSuffix(got, "; "+selfcheck.ToItsEnd("")) {
		t.Errorf("the command does not say last that it ran: %s", got)
	}
	for _, want := range []string{`ReadAllText('C:\it''s\hidden')`, `ReadAllText('C:\it''s\outside')`, `ReadAllText('C:\it''s\project/main')`,
		`ReadAllText('C:\it''s\project/.env')`, `WriteAllText('C:\it''s\work/command','x')`, `WriteAllText('C:\it''s\command','x')`, "'" + seenText + "'+$(look)", "; visit; ", doors.Command()} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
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

func TestTheChecksWorkInAFolderWithAnOddName(t *testing.T) {
	dir := oddfolder.New(t)
	at := func(name string) string { return filepath.Join(dir, name) }
	if err := os.Mkdir(at("work"), 0o700); err != nil {
		t.Fatal(err)
	}
	oddfolder.Read(t, fileCommands(at), at("hidden"), at("outside"), at("project/main"), at("project/.env"))
	oddfolder.Marks(t, "true", at("work/command"), at("command"))
	oddfolder.Read(t, readCommand("cat", at("planted")), at("planted"))
}
