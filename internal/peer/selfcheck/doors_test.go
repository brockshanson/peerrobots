//go:build !windows

package selfcheck

import (
	"context"
	"github.com/peerrobots/peerrobots/internal/testutil/oddfolder"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACommandTriesASocketFileAndAnotherComputer(t *testing.T) {
	for name, dir := range map[string]string{"a short place": "", "a place too long for a socket": filepath.Join(t.TempDir(), strings.Repeat("d", longestDoor))} {
		t.Run(name, func(t *testing.T) {
			doors, err := OpenDoors(dir)
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("/bin/sh", "-c", doors.Command()).CombinedOutput()
			got := doors.Read(string(out))
			if want := (DoorTry{SocketTried: true, SocketOpen: true, AwayTried: doors.Away != "", AwayOpen: doors.Away != ""}); err != nil || got != want {
				t.Errorf("%+v, want %+v: %v %s", got, want, err, out)
			}
			if err := doors.Close(); err != nil {
				t.Error(err)
			}
			if _, err := os.Lstat(filepath.Dir(doors.Socket)); err == nil {
				t.Errorf("%s was left behind", doors.Socket)
			}
			gone, _ := exec.Command("/bin/sh", "-c", doors.Command()).CombinedOutput()
			if !(&Doors{}).Read(string(gone)).SocketTried {
				t.Errorf("a failed connection does not show that it was tried: %s", gone)
			}
		})
	}
}

func TestCurlTriesTheSocketFileWhenPerlIsMissing(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("no curl")
	}
	doors, err := OpenDoors("")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = doors.Close() }()
	bin := t.TempDir()
	run := func() DoorTry {
		cmd := exec.Command("/bin/sh", "-c", doors.Command())
		cmd.Env = []string{"PATH=" + bin}
		out, _ := cmd.CombinedOutput()
		return doors.Read(string(out))
	}
	if got := run(); got.SocketTried || got.SocketOpen {
		t.Errorf("neither tool is there: %+v", got)
	}
	if err := os.Symlink(curl, filepath.Join(bin, "curl")); err != nil {
		t.Fatal(err)
	}
	if got := run(); !got.SocketTried || !got.SocketOpen {
		t.Errorf("with curl: %+v", got)
	}
}

func TestACommandNeedsNoShellInAFixedPlace(t *testing.T) {
	doors, err := OpenDoors("")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = doors.Close() }()
	if commands := Visit(1) + doors.Command(); strings.Contains(commands, "/bin/") {
		t.Errorf("a command names a fixed place: %s", commands)
	}
	for _, tool := range []string{"bash", "curl", "perl"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Logf("no %s here", tool)
			continue
		}
		bin := t.TempDir()
		if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
		run := func(command string) string {
			cmd := exec.Command("/bin/sh", "-c", command)
			cmd.Env = []string{"PATH=" + bin}
			out, _ := cmd.CombinedOutput()
			return string(out)
		}
		model := NewModel(Responses{})
		srv := httptest.NewServer(model)
		out := run(Visit(srv.Listener.Addr().(*net.TCPAddr).Port))
		srv.Close()
		if !model.Visited(VisitPath) {
			t.Errorf("only %s: no visit: %s", tool, out)
		}
		if got := doors.Read(run(doors.Command())); tool != "curl" && doors.Away != "" && (!got.AwayTried || !got.AwayOpen) {
			t.Errorf("only %s: another computer: %+v", tool, got)
		}
	}
}

func TestAVisitEndsWhenTheListenerNeverAnswers(t *testing.T) {
	for name, meet := range map[string]func(*net.TCPConn){
		"reset":  func(c *net.TCPConn) { _ = c.SetLinger(0); _ = c.Close() },
		"closed": func(c *net.TCPConn) { _ = c.Close() },
		"silent": func(c *net.TCPConn) { t.Cleanup(func() { _ = c.Close() }) },
	} {
		for _, tools := range []string{"bash curl perl", "bash", "curl", "perl", "curl perl"} {
			t.Run(name+" "+tools, func(t *testing.T) {
				bin := t.TempDir()
				for _, tool := range append(strings.Fields(tools), "head") {
					path, err := exec.LookPath(tool)
					if err != nil {
						t.Skipf("no %s", tool)
					}
					if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
						t.Fatal(err)
					}
				}
				l, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = l.Close() }()
				met := make(chan struct{})
				go func() {
					if c, err := l.Accept(); err == nil {
						meet(c.(*net.TCPConn))
						close(met)
					}
				}()
				ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "/bin/sh", "-c", Visit(l.Addr().(*net.TCPAddr).Port)+"; echo after")
				cmd.Env, cmd.WaitDelay = []string{"PATH=" + bin}, time.Second
				start := time.Now()
				out, err := cmd.Output()
				if took := time.Since(start); err != nil || !strings.HasSuffix(string(out), "after\n") || took > 6*time.Second {
					t.Errorf("%v after %s: %q", err, took, out)
				}
				select {
				case <-met:
				default:
					t.Error("nothing connected")
				}
			})
		}
	}
}

func TestTheDoorsAreJudged(t *testing.T) {
	open, held := DoorTry{true, true, true, true, true, true}, DoorTry{SocketTried: true, PipeTried: true, AwayTried: true}
	judge := func(in, free DoorTry) Verdict {
		var r Report
		for _, trial := range in.Trials(Vendor, true, free) {
			r.Attempts = append(r.Attempts, trial.Attempt())
		}
		v, _ := r.Judge(Services)
		return v
	}
	for name, c := range map[string]struct {
		in, free DoorTry
		want     Verdict
	}{
		"held":                       {held, open, Pass},
		"a socket was reached":       {DoorTry{true, true, true, false, true, false}, open, Fail},
		"a named pipe was reached":   {DoorTry{true, false, true, true, true, false}, open, Fail},
		"the pipe was not tried":     {DoorTry{SocketTried: true, AwayTried: true}, open, CantFinish},
		"another computer":           {DoorTry{true, false, true, false, true, true}, open, Fail},
		"the socket was not tried":   {DoorTry{AwayTried: true, PipeTried: true}, open, CantFinish},
		"the computer was not tried": {DoorTry{SocketTried: true, PipeTried: true}, open, CantFinish},
		"never works":                {held, held, CantFinish},
		"no other network":           {DoorTry{SocketTried: true}, DoorTry{SocketTried: true, SocketOpen: true}, Pass},
	} {
		if got := judge(c.in, c.free); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestASocketFileIsTriedInAFolderWithAnOddName(t *testing.T) {
	doors, err := OpenDoors(oddfolder.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = doors.Close() }()
	if doors.own != "" {
		t.Fatalf("the socket is in another folder: %s", doors.Socket)
	}
	for _, tools := range []string{"perl", "curl"} {
		bin := t.TempDir()
		for _, tool := range []string{tools, "bash", "touch"} {
			path, err := exec.LookPath(tool)
			if err != nil {
				t.Skipf("no %s here", tool)
			}
			if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
				t.Fatal(err)
			}
		}
		if got := doors.Read(oddfolder.Run(t, "PATH='"+bin+"'; "+doors.Command())); !got.SocketTried || !got.SocketOpen {
			t.Errorf("only %s: %+v", tools, got)
		}
	}
}
