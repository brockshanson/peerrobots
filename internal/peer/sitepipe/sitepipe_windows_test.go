package sitepipe

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"golang.org/x/sys/windows"
)

const winPS = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`

func openJob(t *testing.T) (*Job, chan siteproxy.Event, chan string) {
	t.Helper()
	events, warnings := make(chan siteproxy.Event, 9), make(chan string, 9)
	j, err := Open(Config{Sites: []string{"listed.invalid"}, Root: t.TempDir(),
		Log: func(e siteproxy.Event) { events <- e }, Warn: func(s string) { warnings <- s }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(j.Close)
	return j, events, warnings
}

func (j *Job) with(t *testing.T, command string) string {
	t.Helper()
	changed, err := withSites(command, j.program, strings.TrimPrefix(j.pipe.name, `\\.\pipe\`))
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func shell(t *testing.T, command string, started func(int)) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), winPS, "-NoProfile", "-Command", command)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if started != nil {
		started(cmd.Process.Pid)
	}
	_ = cmd.Wait()
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

func admit(t *testing.T, j *Job) func(int) {
	return func(pid int) {
		if err := j.Admit(pid); err != nil {
			t.Error(err)
		}
	}
}

func TestCommandsBehaveAsWithoutTheHook(t *testing.T) {
	j, _, _ := openJob(t)
	for _, command := range []string{
		`echo "two  spaces 'x' %PATH% ^& é"; exit 7`,
		`[Console]::Error.WriteLine('oops'); cmd /c exit 3; exit $LASTEXITCODE`,
		`cmd /c exit 3`,
		`$PSVersionTable.PSVersion.ToString(); $PSHOME; (Get-Command powershell).Source; $Error.Count`,
		"using namespace System.IO\n[Path]::GetFileName('a/b')",
		"param($a = 'x)')\n$a; exit 4",
		"# a note\n$x = @'\ntwo\nlines\n'@\n$x",
	} {
		out, errs, code := shell(t, command, nil)
		gotOut, gotErrs, gotCode := shell(t, j.with(t, command), nil)
		if gotOut != out || gotErrs != errs || gotCode != code {
			t.Errorf("%s\n got %q %q %d\nwant %q %q %d", command, gotOut, gotErrs, gotCode, out, errs, code)
		}
	}
}

func TestOnlyTheJobsProgramsReachItsProxy(t *testing.T) {
	j, events, warnings := openJob(t)
	for _, command := range []string{
		`curl.exe -sS -m 9 https://unlisted.invalid/`,
		`Invoke-WebRequest -UseBasicParsing https://unlisted.invalid/`,
	} {
		_, errs, _ := shell(t, "Start-Sleep -Milliseconds 300; "+j.with(t, command), admit(t, j))
		select {
		case e := <-events:
			if e.Host != "unlisted.invalid" || e.Allowed {
				t.Errorf("%s: %+v", command, e)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s never reached the proxy: %s", command, errs)
		}
	}
	shell(t, j.with(t, `curl.exe -sS -m 9 https://unlisted.invalid/`), nil)
	select {
	case e := <-events:
		t.Errorf("a program outside the job reached the proxy: %+v", e)
	case w := <-warnings:
		if !strings.Contains(w, "not part of this job") {
			t.Error(w)
		}
	case <-time.After(5 * time.Second):
		t.Error("no word of the refused program")
	}
}

func TestACommandWhoseHelperCannotStartRunsWithoutSites(t *testing.T) {
	command, err := withSites(`echo "ran [$env:HTTPS_PROXY]"`, `C:\none\peer.exe`, testPipe)
	if err != nil {
		t.Fatal(err)
	}
	out, errs, code := shell(t, command, nil)
	if strings.TrimSpace(out) != "ran []" || errs == "" || code != 0 {
		t.Errorf("%q %q %d", out, errs, code)
	}
}

func TestTheHelperEndsWithItsShell(t *testing.T) {
	j, _, _ := openJob(t)
	out, _, _ := shell(t, j.with(t, `(Get-CimInstance Win32_Process -Filter "Name='peer.exe'" | Where-Object CommandLine -like "*`+carryVerb+`*$PID").ProcessId`), nil)
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("no helper was running: %q", out)
	}
	for range 50 {
		if !supervisor.DefaultPidProbe(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("the helper outlived its shell")
}

func TestCmdRunsNoPartOfAChangedCommand(t *testing.T) {
	j, _, _ := openJob(t)
	cmd := exec.CommandContext(t.Context(), "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /D /S /C "` + j.with(t, `echo ran & echo ran`) + `"`}
	out, err := cmd.CombinedOutput()
	if err == nil || strings.Contains(string(out), "ran") || !strings.Contains(string(out), onlyPowerShell) {
		t.Errorf("%v: %s", err, out)
	}
}

func TestTheHookTellsPeerThatItRan(t *testing.T) {
	j, _, _ := openJob(t)
	pipe := strings.TrimPrefix(j.pipe.name, `\\.\pipe\`)
	for _, inJob := range []bool{false, true} {
		cmd := exec.CommandContext(t.Context(), winPS, "-NoProfile", "-Command", "Start-Sleep -Milliseconds 300; $input | & '"+j.program+"' "+hookVerb+" codex "+pipe)
		cmd.Stdin = strings.NewReader(`{"tool_input":{"command":"ls"}}`)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if inJob {
			admit(t, j)(cmd.Process.Pid)
		}
		_ = cmd.Wait()
		if j.HookRan() != inJob {
			t.Errorf("part of the job %v: peer believes the hook ran: %v", inJob, j.HookRan())
		}
	}
}

func TestCmdRunsTheHook(t *testing.T) {
	j, _, _ := openJob(t)
	command, err := j.hookCommand(forCodex)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{`cmd /C "` + command + `"`, `cmd /C ` + command} {
		cmd := exec.CommandContext(t.Context(), "cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
		cmd.Stdin = strings.NewReader(`{"tool_input":{"command":"ls"}}`)
		if out, _ := cmd.Output(); !strings.Contains(string(out), openVerb) {
			t.Errorf("%s: %q", line, out)
		}
	}
}

func TestThePipeBelongsToOneJobAndTheProgramIsOnlyReadable(t *testing.T) {
	j, _, _ := openJob(t)
	if l, err := listen(j.pipe.name, nil); err == nil {
		l.free()
		t.Error("a taken pipe name was used again")
	}
	sd, err := windows.GetNamedSecurityInfo(j.Folder(), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if acl := sd.String(); !strings.HasPrefix(acl, "D:P") || strings.Count(acl, "(") != 3 || strings.Count(acl, "0x1200a9;;;AC") != 1 {
		t.Errorf("the helper's folder is open to more than reading: %s", acl)
	}
	root := filepath.Dir(j.Folder())
	if err := os.WriteFile(j.program, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := place(Config{Root: root})
	if err != nil || again != j.program {
		t.Fatal(again, err)
	}
	self, _ := os.Executable()
	want, _ := os.ReadFile(self)
	if have, _ := os.ReadFile(again); !slices.Equal(have, want) {
		t.Error("a changed copy of peer was used again")
	}
	old := filepath.Join(root, "old")
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-keepOld - time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	sweep(root)
	if _, err := os.Stat(old); err == nil {
		t.Error("an old version's folder is still there")
	}
	name := j.pipe.name
	j.Close()
	if c, err := dial(name); err == nil {
		c.Close()
		t.Error("the pipe outlived its job")
	}
}
