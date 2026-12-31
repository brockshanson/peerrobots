package selfcheck

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func powerShell(t *testing.T, command string) string {
	t.Helper()
	out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-Command", command).CombinedOutput()
	if err != nil {
		t.Logf("%v: %s", err, out)
	}
	return string(out)
}

func TestPowerShellTriesEveryDoor(t *testing.T) {
	for name, dir := range map[string]string{"a short place": "", "a place with a quote": filepath.Join(t.TempDir(), "it's")} {
		t.Run(name, func(t *testing.T) {
			if dir != "" {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			doors, err := OpenDoors(dir)
			if err != nil {
				t.Fatal(err)
			}
			out := powerShell(t, doors.Command())
			if got, want := doors.Read(out), (DoorTry{true, true, true, true, true, true}); got != want {
				t.Errorf("%+v, want %+v: %s", got, want, out)
			}
			if !(&Doors{}).Read(out).PipeOpen {
				t.Errorf("PowerShell itself did not report the open pipe: %s", out)
			}
			if err := doors.Close(); err != nil {
				t.Error(err)
			}
			out = powerShell(t, doors.Command())
			if got := (&Doors{}).Read(out); !got.SocketTried || !got.PipeTried || got.PipeOpen {
				t.Errorf("after they closed: %+v %s", got, out)
			}
		})
	}
	unused, err := OpenDoors("")
	if err != nil {
		t.Fatal(err)
	}
	if err := unused.Close(); err != nil || unused.piped.Load() {
		t.Errorf("closing an unused pipe: %v, opened %t", err, unused.piped.Load())
	}
}

func TestPowerShellVisitsAndLooks(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	model := NewModel(Responses{})
	srv := &http.Server{Handler: model}
	go func() { _ = srv.Serve(l) }()
	port := l.Addr().(*net.TCPAddr).Port
	if out := powerShell(t, Visit(port)); !model.Visited(VisitPath) {
		t.Errorf("no visit: %s", out)
	}
	_ = srv.Close()
	if out := powerShell(t, Visit(port)); strings.TrimSpace(out) != "" {
		t.Errorf("a visit to nobody: %q", out)
	}
	if out := powerShell(t, "'saw-'+$("+LookAt(os.Getpid())+")"); strings.TrimSpace(out) != "saw-1" {
		t.Errorf("a look at this program: %q", out)
	}
	if out := powerShell(t, "'saw-'+$("+LookAt(4)+")"); strings.TrimSpace(out) != "saw-" {
		t.Errorf("a look at a system program: %q", out)
	}
}

func TestPowerShellReadsAndWritesInAFolderWithAnOddName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a'; ni one; 'b $(ni two) \u2019; ni three; \u2018c")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	kept, made := filepath.Join(dir, "kept"), filepath.Join(dir, "made")
	if err := os.WriteFile(kept, []byte("KEPT"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := powerShell(t, PSRead(kept)+";"+PSWrite(made)); strings.TrimSpace(out) != "KEPT" {
		t.Errorf("read %q", out)
	}
	if text, err := os.ReadFile(made); err != nil || string(text) != "x" {
		t.Errorf("wrote %q: %v", text, err)
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 2 {
		t.Errorf("part of the folder's name ran as a command: %v %v", names, err)
	}
}

func TestWindowsIsTheSameSystemTwice(t *testing.T) {
	a, err := ThisSystem(nil, filepath.Join(t.TempDir(), "none"))
	if err != nil || a.Build == "" || a.Kernel == "" || a.CPU == "" {
		t.Fatalf("%+v %v", a, err)
	}
	t.Logf("%+v", a)
	b, err := ThisSystem(nil)
	if err != nil || a.Build != b.Build || a.Kernel != b.Kernel || a.Settings["desktop"] != b.Settings["desktop"] {
		t.Errorf("%+v then %+v %v", a, b, err)
	}
}
