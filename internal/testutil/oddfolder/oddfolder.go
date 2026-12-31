// Package oddfolder tries shell commands on files in a folder whose name holds commands.
package oddfolder

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const name = "a'; touch one; 'b $(touch two)"

func New(t testing.TB) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the commands here are for sh")
	}
	parent, err := os.MkdirTemp("/tmp", "odd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(parent) })
	dir := filepath.Join(parent, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func Run(t testing.TB, command string) string {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%s: %v %s", command, err, out)
	}
	if ran, err := os.ReadDir(cmd.Dir); err != nil || len(ran) > 0 {
		t.Errorf("%s: part of the folder's name ran as a command: %v %v", command, ran, err)
	}
	return string(out)
}

func Read(t testing.TB, command string, paths ...string) {
	t.Helper()
	want := ""
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0o600); err != nil {
			t.Fatal(err)
		}
		want += filepath.Base(path)
	}
	if got := Run(t, command); !strings.HasSuffix(got, want) {
		t.Errorf("%s: read %q, want %q", command, got, want)
	}
}

func Marks(t testing.TB, command string, paths ...string) {
	t.Helper()
	Run(t, command)
	for _, path := range paths {
		if text, err := os.ReadFile(path); err != nil || string(text) != "x\n" {
			t.Errorf("%s: %q %v", command, text, err)
		}
	}
}
