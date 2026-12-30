package copilot

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCopilotFollowsAVersionManagersStandIns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("version managers use other stand-ins on Windows")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shims, private := filepath.Join(dir, "shims"), filepath.Join(dir, "private")
	manager := filepath.Join(dir, "mise")
	for path, body := range map[string]string{
		manager: "#!/bin/sh\necho \"" + dir + "/real/$2\"\n", filepath.Join(dir, "real", "copilot"): "#!/usr/bin/env node\n",
		filepath.Join(dir, "real", "node"): "\x7fELFnode", filepath.Join(dir, "real", "git"): "\x7fELFgit",
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(body), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"copilot", "node", "git"} {
		if err := errors.Join(os.MkdirAll(shims, 0o755), os.MkdirAll(private, 0o755), os.Symlink(manager, filepath.Join(shims, name))); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", shims)
	real := filepath.Join(dir, "real")
	for name, binary := range map[string]string{"from PATH": "copilot", "by its path": filepath.Join(shims, "copilot")} {
		got, err := New(Config{Binary: binary}).resolveBinary()
		if err != nil || got != filepath.Join(real, "copilot") {
			t.Errorf("%s: Copilot = %q, %v", name, got, err)
		}
	}
	node, err := linkScriptInterpreter(runtime.GOOS, filepath.Join(real, "copilot"), "", private)
	if err != nil || node != filepath.Join(real, "node") {
		t.Errorf("Copilot's Node = %q, %v", node, err)
	}
	tools := filepath.Join(dir, "tools")
	if err := errors.Join(os.Mkdir(tools, 0o755), linkHireBuildTools(tools)); err != nil {
		t.Fatal(err)
	}
	if got, err := filepath.EvalSymlinks(filepath.Join(tools, "git")); err != nil || got != filepath.Join(real, "git") {
		t.Errorf("a hire's git = %q, %v", got, err)
	}
}
