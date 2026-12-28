// Package cassette installs tools/cassette/replay as a fake seat binary for
// tests that need a real process behind a driver's real argv.
package cassette

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

type Call struct {
	Argv     []string `json:"argv"`
	EnvNames []string `json:"env_names"`
	Cassette string   `json:"cassette"`
	Miss     string   `json:"miss"`
}

func moduleRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// Install builds the replay binary once per test process and places a copy
// named seat in a fresh directory with cassetteDir's files beside it.
func Install(t testing.TB, seat, cassetteDir string) (exe, dir string) {
	t.Helper()
	dir = t.TempDir()
	exe = filepath.Join(dir, seat)
	flags := "-X main.cassetteDir=" + filepath.Join(dir, "cassettes")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-ldflags", flags, "-o", exe, "./tools/cassette/replay")
	cmd.Dir = moduleRoot()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cassette: build replay: %v", &buildError{err, string(b)})
	}
	if err := os.MkdirAll(filepath.Join(dir, "cassettes"), 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cassetteDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			copyFile(t, filepath.Join(cassetteDir, e.Name()), filepath.Join(dir, "cassettes", e.Name()), 0o644)
		}
	}
	return exe, dir
}

func Calls(t testing.TB, dir string) []Call {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "cassettes", "calls.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var calls []Call
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var c Call
		if json.Unmarshal(sc.Bytes(), &c) == nil {
			calls = append(calls, c)
		}
	}
	return calls
}

type buildError struct {
	err error
	out string
}

func (e *buildError) Error() string { return e.err.Error() + ": " + e.out }

func copyFile(t testing.TB, src, dst string, mode os.FileMode) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, mode); err != nil {
		t.Fatal(err)
	}
}
