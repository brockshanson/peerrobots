package gemini

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
)

func TestHomebrewsAgyIsPinnedAsTheProgramItStarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew's script needs a Unix path")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script, pinned := filepath.Join(dir, "agy"), map[string]bool{}
	for _, version := range []string{"1.6.4", "1.6.5"} {
		program := filepath.Join(dir, version, "antigravity")
		if err := errors.Join(os.Mkdir(filepath.Dir(program), 0o700), os.WriteFile(program, []byte("\x7fELF"+version), 0o700),
			os.WriteFile(script, []byte("#!/bin/bash\nAGY_CLI_DISABLE_AUTO_UPDATE=\"true\" exec \""+program+"\"  \"$@\"\n"), 0o700)); err != nil {
			t.Fatal(err)
		}
		b, err := resolveAgyWith(func(string) string { return "" }, func(string) (string, error) { return script, nil })
		if err != nil || b.Path != program || b.identityPath != program {
			t.Fatalf("agy = %+v, %v; want %s", b, err, program)
		}
		f, err := agyfreeze.SHA256File(b.Path)
		if err != nil {
			t.Fatal(err)
		}
		pinned[f] = true
	}
	if len(pinned) != 2 {
		t.Error("an updated agy would look like the old one")
	}
}

func TestAgyBehindSeveralScriptsIsPinnedAsItsProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Homebrew's script needs a Unix path")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	starts := func(program string) string {
		return fmt.Sprintf("#!/bin/bash\nAGY_CLI_DISABLE_AUTO_UPDATE=\"true\" exec \"%s\"  \"$@\"\n", program)
	}
	program := put("antigravity", "\x7fELF")
	command := put("mine", starts(put("agy", starts(program))))
	b, err := bindAgyPath(command, agySourcePath)
	if err != nil || b.Path != program {
		t.Fatalf("agy = %+v, %v; want %s", b, err, program)
	}
	if _, err := bindAgyPath(put("loop", starts(filepath.Join(dir, "loop"))), agySourcePath); err == nil {
		t.Error("a script that starts itself was accepted")
	}
	script := put("late", starts(program))
	id, err := statIdentity(script)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := freezeAgyBinary(agyBinary{Path: script, identityPath: script, Identity: id, Source: agySourcePath}); err == nil {
		_ = f.close()
		t.Errorf("peer pinned the script and would run %s", f.binary.Path)
	}
}
