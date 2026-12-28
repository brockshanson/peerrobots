package driver

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNPMCopilotProgramFindsWhatTheLoaderStarts(t *testing.T) {
	for _, system := range []string{"darwin", "linux"} {
		for _, arch := range []string{"arm64", "x64"} {
			for _, nested := range []bool{false, true} {
				packages := filepath.Join(resolvedFixturePath(t, t.TempDir()), "node_modules", "@github")
				loader := writeStoreFixture(t, filepath.Join(packages, "copilot", "npm-loader.js"), "#!/usr/bin/env node\n")
				if got, err := NPMCopilotProgram(loader, system); !errors.Is(err, ErrNoNPMCopilot) {
					t.Errorf("found %s in a package without a program, %v", got, err)
				}
				program := filepath.Join(packages, "copilot-"+system+"-"+arch, "copilot")
				if nested {
					program = filepath.Join(packages, "copilot", "node_modules", "@github", "copilot-"+system+"-"+arch, "copilot")
				}
				writeStoreFixture(t, program, nativeBody)
				command := filepath.Join(t.TempDir(), "copilot")
				if err := os.Symlink(loader, command); err != nil {
					t.Skip(err)
				}
				if got, err := NPMCopilotProgram(command, system); err != nil || got != program {
					t.Errorf("program %q, want %q (%v)", got, program, err)
				}
			}
		}
	}
	other := writeStoreFixture(t, filepath.Join(t.TempDir(), "index.js"), "#!/usr/bin/env node\n")
	if got, err := NPMCopilotProgram(other, "darwin"); err != nil || got != other {
		t.Errorf("another script = %q, %v; want it unchanged", got, err)
	}
}

func TestAgyProgramReadsOnlyHomebrewsScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew's script needs a Unix path")
	}
	dir := resolvedFixturePath(t, t.TempDir())
	program := writeStoreFixture(t, filepath.Join(dir, "1.6.4,46", "antigravity"), nativeBody)
	brew := "#!/bin/bash\nAGY_CLI_DISABLE_AUTO_UPDATE=\"true\" exec \"" + program + "\"  \"$@\"\n"
	for name, tc := range map[string]struct {
		text  string
		opens bool
	}{
		"homebrew":        {brew, true},
		"another setting": {strings.Replace(brew, "AGY_CLI_DISABLE_AUTO_UPDATE", "DYLD_INSERT_LIBRARIES", 1), false},
		"a second line":   {brew + "echo done\n", false},
		"a line before":   {strings.Replace(brew, "\nAGY", "\necho hi\nAGY", 1), false},
		"an argument":     {strings.Replace(brew, "\"$@\"", "--yolo \"$@\"", 1), false},
		"an expansion":    {strings.Replace(brew, program, "$HOME/agy", 1), false},
		"a relative path": {strings.Replace(brew, program, "agy", 1), false},
		"a program":       {nativeBody, false},
	} {
		script := writeStoreFixture(t, filepath.Join(t.TempDir(), "agy"), tc.text)
		want := script
		if tc.opens {
			want = program
		}
		if got, err := AgyProgram(script); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, want)
		}
	}
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	if got, err := AgyProgram(writeStoreFixture(t, filepath.Join(t.TempDir(), "agy"), brew)); err == nil {
		t.Errorf("a script whose program is gone = %q, want an error", got)
	}
}

func TestStoreSourceTakesTheProgramBehindAScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("npm's Windows files are tested in the copilot package")
	}
	dir := resolvedFixturePath(t, t.TempDir())
	loader := writeStoreFixture(t, filepath.Join(dir, "node_modules", "@github", "copilot", "npm-loader.js"), "#!/usr/bin/env node\n")
	copilot := writeStoreFixture(t, filepath.Join(dir, "node_modules", "@github", "copilot-"+runtime.GOOS+"-x64", "copilot"), nativeBody)
	antigravity := writeStoreFixture(t, filepath.Join(dir, "antigravity"), nativeBody)
	agy := writeStoreFixture(t, filepath.Join(dir, "agy"), "#!/bin/bash\nAGY_CLI_DISABLE_AUTO_UPDATE=\"true\" exec \""+antigravity+"\"  \"$@\"\n")
	want := map[string][2]string{"gemini": {agy, antigravity}}
	if runtime.GOOS == "darwin" {
		want["copilot"] = [2]string{loader, copilot}
	}
	for seat, files := range want {
		if src, err := StoreSource(seat, files[0], "no-such-node"); err != nil || src.File != files[1] || src.Node != "" {
			t.Errorf("%s: %+v, %v; want only %s", seat, src, err, files[1])
		}
	}
}

func TestCodexFromOpenAIsInstallerIsPinnedAndSaved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenAI's shell installer runs on macOS and Linux")
	}
	release := filepath.Join(resolvedFixturePath(t, t.TempDir()), "releases", "0.180.0")
	program := writeStoreFixture(t, filepath.Join(release, "bin", "codex"), nativeBody)
	writeStoreFixture(t, filepath.Join(release, "codex-package.json"), `{"layoutVersion":1,"entrypoint":"bin/codex"}`)
	writeStoreFixture(t, filepath.Join(release, "codex-path", "rg"), nativeBody)
	writeStoreFixture(t, filepath.Join(release, "codex-resources", "a"), "a")
	if err := os.Symlink("bin/codex", filepath.Join(release, "codex")); err != nil {
		t.Skip(err)
	}
	pinned, err := PinCodexSeatExecutable(program, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pinned.Close(); err != nil {
		t.Error(err)
	}
	if e := storeSeat(t, "codex", program); e.Files["bin/codex"] == "" || e.Files["codex"] != "" {
		t.Errorf("saved %v, want the program and no link", e.Files)
	}
}
