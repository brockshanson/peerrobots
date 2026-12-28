// Package fakecli builds native, configurable command fixtures for tests.
//
// Test suites used to put shell text at the command path. That exercises the
// intended exec boundary on Unix but cannot cross the Windows CreateProcess
// boundary. The fixture command is a small Go executable that reads a JSON
// sidecar, so tests can still observe argv, cwd, stdin, and exit behaviour.
package fakecli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

const commandPackage = "github.com/peerrobots/peerrobots/internal/testutil/fakecli/cmd"

// Config controls one installed fixture command.
type Config struct {
	Stdout      string     `json:"stdout,omitempty"`
	Stderr      string     `json:"stderr,omitempty"`
	StdoutBytes int        `json:"stdout_bytes,omitempty"`
	StderrBytes int        `json:"stderr_bytes,omitempty"`
	ExitCode    int        `json:"exit_code,omitempty"`
	Sleep       bool       `json:"sleep,omitempty"`
	DrainStdin  bool       `json:"drain_stdin,omitempty"`
	Record      *Record    `json:"record,omitempty"`
	Responses   []Response `json:"responses,omitempty"`
	PassThrough string     `json:"pass_through,omitempty"`
}

// Record writes an execution observation to Path.
//
// Args is either "space" (one argv line) or "lines" (one argument per line).
// ArgIndex selects a single argument instead. Cwd is written first when set.
type Record struct {
	Path     string `json:"path"`
	Append   bool   `json:"append,omitempty"`
	Cwd      bool   `json:"cwd,omitempty"`
	Args     string `json:"args,omitempty"`
	ArgIndex *int   `json:"arg_index,omitempty"`
	Text     string `json:"text,omitempty"`
	Env      bool   `json:"env,omitempty"`
}

// Response replaces the default process result when an argument matches.
type Response struct {
	Args        []string `json:"args,omitempty"`
	ExactArgs   bool     `json:"exact_args,omitempty"`
	ArgIndex    int      `json:"arg_index"`
	ArgEquals   string   `json:"arg_equals"`
	ArgContains string   `json:"arg_contains,omitempty"`
	Stdout      string   `json:"stdout,omitempty"`
	Stderr      string   `json:"stderr,omitempty"`
	StdoutBytes int      `json:"stdout_bytes,omitempty"`
	StderrBytes int      `json:"stderr_bytes,omitempty"`
	ExitCode    int      `json:"exit_code,omitempty"`
	Sleep       bool     `json:"sleep,omitempty"`
	WritePath   string   `json:"write_path,omitempty"`
	WriteText   string   `json:"write_text,omitempty"`
	WriteArg    *int     `json:"write_arg,omitempty"`
	WriteEnv    string   `json:"write_env,omitempty"`
	WriteSuffix string   `json:"write_suffix,omitempty"`
	ProbeEnv    string   `json:"probe_env,omitempty"`
	ProbeSuffix string   `json:"probe_suffix,omitempty"`
	IfPresent   string   `json:"if_present,omitempty"`
	IfAbsent    string   `json:"if_absent,omitempty"`
}

// Arg returns an argument index suitable for Record.ArgIndex.
func Arg(index int) *int { return &index }

// ForArg returns an argument-specific reply.
func ForArg(index int, value, stdout string, exitCode int) Response {
	return Response{ArgIndex: index, ArgEquals: value, Stdout: stdout, ExitCode: exitCode}
}

// Path returns the native executable filename that Go writes on this host.
func Path(dir, name string) string {
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		name += ".exe"
	}
	return filepath.Join(dir, name)
}

var (
	buildOnce sync.Once
	program   []byte
	buildErr  error
)

func fixtureProgram() ([]byte, error) {
	buildOnce.Do(func() { program, buildErr = buildFixture() })
	return program, buildErr
}

func buildFixture() ([]byte, error) {
	dir, err := os.MkdirTemp("", "peer-fakecli-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	built := Path(dir, "fixture")
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", built, commandPackage)
	_, self, _, _ := runtime.Caller(0)
	cmd.Dir = filepath.Dir(self)
	if output, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build fake CLI: %w\n%s", err, output)
	}
	return os.ReadFile(built)
}

// Install writes a native fixture command and its private JSON configuration.
// It returns the executable path, including .exe on Windows.
func Install(t testing.TB, dir, name string, cfg Config) string {
	t.Helper()
	program, err := fixtureProgram()
	if err != nil {
		t.Fatal(err)
	}
	target := Path(dir, name)
	if err := publish(program, target); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target+".json", raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return target
}

func publish(image []byte, target string) error {
	out, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+"-*")
	if err != nil {
		return err
	}
	staged := out.Name()
	_, writeErr := out.Write(image)
	closeErr := out.Close()
	if writeErr != nil || closeErr != nil {
		os.Remove(staged)
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}
	if err := os.Chmod(staged, 0o700); err != nil {
		os.Remove(staged)
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		os.Remove(staged)
		return fmt.Errorf("publish the fake over %s (macOS kills one overwritten after it ran): %w", target, err)
	}
	return nil
}
