package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/testutil/realtemp"
)

func assertStartDenied(t *testing.T, out, errout *os.File, path string) {
	t.Helper()
	stderr, stdout := readFile(t, errout.Name()), readFile(t, out.Name())
	if strings.Contains(stderr, "start_denied_marker") && containsDenyPath(stderr, path) {
		return
	}
	var wire struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Failure struct {
			Code string `json:"code"`
		} `json:"failure"`
		Warnings []string `json:"warnings"`
	}
	if json.Unmarshal([]byte(stdout), &wire) == nil && wire.Error.Code == "start_denied_marker" && containsDenyPath(wire.Error.Message, path) {
		return
	}
	if wire.Failure.Code == "start_denied_marker" {
		for _, warning := range wire.Warnings {
			if containsDenyPath(warning, path) {
				return
			}
		}
	}
	t.Fatalf("denial did not name the stable code and matched path: stderr=%s stdout=%s", stderr, stdout)
}

func containsDenyPath(text, path string) bool {
	normalize := func(v string) string {
		return strings.ToLower(strings.ReplaceAll(v, "/", `\`))
	}
	return strings.Contains(normalize(text), normalize(path))
}

func TestStartDenyGateRefusesEveryCLIStartBeforeState(t *testing.T) {
	oldAsk, oldHire, oldPlanned, oldStart := resolveAskLauncher, resolveHireLauncher, resolvePlannedHireLauncher, startAskWorkerProcess
	launcher := func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &unknownFlagTestLauncher{}, model, effort, nil
	}
	resolveAskLauncher, resolveHireLauncher, resolvePlannedHireLauncher = launcher, launcher, launcher
	startAskWorkerProcess = func(*exec.Cmd) error { return errors.New("offline worker start") }
	t.Cleanup(func() {
		resolveAskLauncher, resolveHireLauncher, resolvePlannedHireLauncher, startAskWorkerProcess = oldAsk, oldHire, oldPlanned, oldStart
	})
	for _, tc := range []struct {
		name string
		run  func(*os.File, *os.File) int
	}{
		{"ask", func(out, err *os.File) int { return runAsk([]string{"codex", "brief", "--json"}, out, err) }},
		{"detached ask", func(out, err *os.File) int { return runAsk([]string{"codex", "brief", "--detach", "--json"}, out, err) }},
		{"hire", func(out, err *os.File) int { return runHire([]string{"codex", "brief"}, out, err) }},
		{"planned hire", func(out, err *os.File) int {
			return runHire([]string{"--planned", "--json", "codex", "brief"}, out, err)
		}},
		{"nudge", func(out, err *os.File) int {
			return runNudge([]string{"eng_start_deny", "correct it", "--json"}, out, err)
		}},
		{"nudge brief file", func(out, err *os.File) int {
			return runNudge([]string{"eng_start_deny", "--brief-file", filepath.Join(os.TempDir(), "absent-peer-brief", "m.txt"), "--json"}, out, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := realtemp.Dir(t)
			cwd := filepath.Join(root, "nested")
			if err := os.Mkdir(cwd, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".peerrobots.deny"), []byte("operator hold"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Chdir(cwd)
			registryRoot := filepath.Join(t.TempDir(), "registry")
			worktreeRoot := filepath.Join(t.TempDir(), "worktrees")
			t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
			t.Setenv("PEER_WORKTREE_ROOT", worktreeRoot)
			out, err := withFakeStdio(t, t.TempDir(), "")
			if code := tc.run(out, err); code != exitRefused {
				t.Fatalf("exit = %d, want refused; stderr=%s", code, readFile(t, err.Name()))
			}
			for _, path := range []string{registryRoot, worktreeRoot} {
				if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
					t.Fatalf("denied %s created %s: %v", tc.name, path, statErr)
				}
			}
			assertStartDenied(t, out, err, root)
		})
	}
}

func TestStartDenyGateRefusesAttachmentBeforeState(t *testing.T) {
	old := resolveAskLauncher
	resolveAskLauncher = func(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &unknownFlagTestLauncher{}, model, effort, nil
	}
	t.Cleanup(func() { resolveAskLauncher = old })
	root := realtemp.Dir(t)
	blocked := filepath.Join(root, "blocked")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(blocked, "input.txt")
	if err := os.WriteFile(attachment, []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, ".peerrobots.deny"), []byte("operator hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	registryRoot := filepath.Join(t.TempDir(), "registry")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	out, err := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk([]string{"codex", "brief", "--attach", attachment, "--json"}, out, err); code != exitRefused {
		t.Fatalf("exit = %d, want refused; stderr=%s", code, readFile(t, err.Name()))
	}
	if _, statErr := os.Stat(registryRoot); !os.IsNotExist(statErr) {
		t.Fatalf("attachment denial created registry root: %v", statErr)
	}
	assertStartDenied(t, out, err, blocked)
}
