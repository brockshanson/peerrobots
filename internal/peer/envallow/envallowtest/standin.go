package envallowtest

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// AsdfStandIn puts asdf's stand-in for name in a project and returns it.
func AsdfStandIn(t *testing.T, name, answer string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("version managers use other stand-ins on Windows")
	}
	project := t.TempDir()
	manager, shim := filepath.Join(project, "asdf"), filepath.Join(project, name)
	if err := errors.Join(os.WriteFile(manager, []byte("#!/bin/sh\n"+answer+"\n"), 0o700),
		os.WriteFile(shim, []byte("#!/bin/sh\nexec "+manager+" exec \""+name+"\" \"$@\"\n"), 0o700)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	return shim
}

// OnlyOutside prints version only when it runs outside the project it is in.
func OnlyOutside(t *testing.T, name, version string) string {
	t.Helper()
	return AsdfStandIn(t, name, "[ \"$PWD\" = / ] && echo '"+version+"'")
}

// NodeAgent puts an npm agent on PATH whose Node, a stand-in, answers only outside the project.
func NodeAgent(t *testing.T, name, answer string) {
	t.Helper()
	project := filepath.Dir(OnlyOutside(t, "node", answer))
	if err := os.WriteFile(filepath.Join(project, name), []byte("#!/usr/bin/env node\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", project+":/usr/bin:/bin")
}
