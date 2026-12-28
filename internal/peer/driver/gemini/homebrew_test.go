package gemini

import (
	"errors"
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
