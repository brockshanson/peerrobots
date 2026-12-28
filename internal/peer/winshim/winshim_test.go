package winshim

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeShim(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

var currentShim = crlf(`@SETLOCAL
@IF EXIST "%~dp0\node.exe" (
  "%~dp0\node.exe"  "%~dp0\node_modules\@openai\codex\bin\codex.js" %*
) ELSE (
  @SET PATHEXT=%PATHEXT:;.JS;=;%
  node  "%~dp0\node_modules\@openai\codex\bin\codex.js" %*
)
`)

var olderShim = crlf(`@ECHO off
GOTO start
:find_dp0
SET dp0=%~dp0
EXIT /b
:start
SETLOCAL
CALL :find_dp0
IF EXIST "%dp0%\node.exe" (
  SET "_prog=%dp0%\node.exe"
) ELSE (
  SET "_prog=node"
)
endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & "%_prog%"  "%dp0%\node_modules\@openai\codex\bin\codex.js" %*
`)

func TestResolvePath_NpmShimsBecomeNodePlusScript(t *testing.T) {
	for name, body := range map[string]string{"current": currentShim, "older": olderShim} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			script := filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js")
			if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(script, []byte("// codex"), 0o644); err != nil {
				t.Fatal(err)
			}
			node := writeShim(t, dir, "node.exe", "") // the shim prefers node.exe beside it
			shim := writeShim(t, dir, "codex.cmd", body)
			r, err := ResolvePath(shim)
			if err != nil {
				t.Fatalf("ResolvePath: %v", err)
			}
			if r.Path != node || len(r.Args) != 1 || r.Args[0] != script || r.Shim != shim {
				t.Fatalf("resolution = %+v, want node %s + script %s", r, node, script)
			}
		})
	}
}

func TestResolvePath_RealExecutableUnchanged(t *testing.T) {
	p := writeShim(t, t.TempDir(), "claude.exe", "")
	r, err := ResolvePath(p)
	if err != nil || r.Path != p || r.Args != nil || r.Shim != "" {
		t.Fatalf("ResolvePath(.exe) = %+v, %v; want it unchanged", r, err)
	}
}

func TestResolvePath_UnknownBatchIsRefused(t *testing.T) {
	p := writeShim(t, t.TempDir(), "codex.cmd", crlf("@echo off\nsomething.exe %*\n"))
	if _, err := ResolvePath(p); !errors.Is(err, ErrUnreadableShim) {
		t.Fatalf("err = %v, want ErrUnreadableShim", err)
	}
}

func TestResolvePath_MissingScript(t *testing.T) {
	p := writeShim(t, t.TempDir(), "codex.cmd", currentShim)
	if _, err := ResolvePath(p); err == nil {
		t.Fatal("want an error for a shim whose script is missing")
	}
}

func TestCommandContext_UnreadableShimFailsAtStart(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("batch shims exist on windows only")
	}
	dir := t.TempDir()
	writeShim(t, dir, "peer-fake-seat.cmd", crlf("@echo off\nsomething.exe %*\n"))
	t.Setenv("PATH", dir)
	cmd := CommandContext(context.Background(), "peer-fake-seat", "prompt & calc.exe")
	if err := cmd.Start(); !errors.Is(err, ErrUnreadableShim) {
		t.Fatalf("Start = %v, want ErrUnreadableShim", err)
	}
}
