package shelltext

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const awkward = "it's $HOME `x` \u2019; echo OUT; \u2018 end"

func TestQuotedTextStaysText(t *testing.T) {
	for platform, want := range map[string]string{
		"windows": "'it''s $HOME `x` \u2019\u2019; echo OUT; \u2018\u2018 end'",
		"darwin":  `'it'\''s $HOME ` + "`x` \u2019; echo OUT; \u2018 end'",
	} {
		if got := Quote(platform, awkward); got != want {
			t.Errorf("%s: %s", platform, got)
		}
	}
	if got := Run("windows", `C:\a b\it's.exe`); got != `& 'C:\a b\it''s.exe'` {
		t.Errorf("a program on Windows: %s", got)
	}
	if got := Run("linux", "/a b/x"); got != "'/a b/x'" {
		t.Errorf("a program on Linux: %s", got)
	}
}

func TestThePrintedCommandRunsInThisSystemsShell(t *testing.T) {
	shell := func(line string) (string, error) {
		name, args := "/bin/sh", []string{"-c", line}
		if runtime.GOOS == "windows" {
			script := filepath.Join(t.TempDir(), "line.ps1")
			if err := os.WriteFile(script, []byte("\ufeff[Console]::OutputEncoding=[Text.Encoding]::UTF8\n"+line+"\n"), 0o600); err != nil {
				return "", err
			}
			name, args = "powershell.exe", []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script}
		}
		out, err := exec.Command(name, args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	echo := "printf %s "
	if runtime.GOOS == "windows" {
		echo = "Write-Output "
	}
	if got, err := shell(echo + Quote(runtime.GOOS, awkward)); err != nil || got != awkward {
		t.Errorf("printed %q, %v", got, err)
	}
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "it's a $HOME folder", "standin.exe")
	if err := os.Mkdir(filepath.Dir(program), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, self, 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := shell(Run(runtime.GOOS, program) + " '-test.list=TestQuoted'"); err != nil || got != "TestQuotedTextStaysText" {
		t.Errorf("the stand-in said %q, %v", got, err)
	}
}
