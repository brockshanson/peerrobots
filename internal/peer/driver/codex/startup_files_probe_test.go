package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func TestCodexStartupFilesDoNotReachCommands(t *testing.T) {
	requireUnfencedCodexSandbox(t)
	if leaked := startupFileLeaks(t, nil); !strings.Contains(leaked, "LEAK_") {
		t.Fatalf("control leg saw no planted export, so the shipped leg would prove nothing:\n%s", leaked)
	}
	if leaked := startupFileLeaks(t, startupFileArgs()); strings.Contains(leaked, "LEAK_") {
		t.Fatalf("a startup-file export reached a codex command:\n%s", leaked)
	}
}

func startupFileLeaks(t *testing.T, extra []string) string {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{".bash_profile", ".bashrc", ".profile", ".zshenv", ".zprofile", ".zshrc", ".zlogin"} {
		line := "export LEAK_" + strings.ToUpper(strings.TrimPrefix(name, ".")) + "=1\n"
		if err := os.WriteFile(filepath.Join(home, name), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	calls := []map[string]any{{}, {"login": true}}
	for _, shell := range []string{"/bin/zsh", "/bin/bash"} {
		if _, err := os.Stat(shell); err == nil {
			calls = append(calls, map[string]any{"shell": shell})
		}
	}
	for _, call := range calls {
		call["cmd"] = "echo RAN; env | grep -o '^LEAK_[A-Z_]*'"
	}
	return scriptedCommandOutputs(t, probeCodexHome(t), home, t.TempDir(), append([]string{"--sandbox", "read-only"}, extra...), calls)
}

func probeCodexHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(".", "startup-files-codex-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if dir, err = filepath.Abs(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func scriptedCommandOutputs(t *testing.T, codexHome, home, workdir string, extra []string, calls []map[string]any) string {
	t.Helper()
	var mu sync.Mutex
	turn, outputs := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var body struct{ Input []struct{ Output any } }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		outputs = ""
		for _, in := range body.Input {
			if in.Output != nil {
				outputs += fmt.Sprintln(in.Output)
			}
		}
		item := map[string]any{"type": "message", "role": "assistant", "id": "m", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}
		if turn < len(calls) {
			raw, _ := json.Marshal(calls[turn])
			item = map[string]any{"type": "function_call", "call_id": fmt.Sprintf("c%d", turn), "name": "exec_command", "arguments": string(raw)}
		}
		turn++
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": "r"}},
			{"type": "response.output_item.done", "item": item},
			{"type": "response.completed", "response": map[string]any{"id": "r", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}},
		} {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		}
	}))
	defer srv.Close()

	args := append([]string{"exec", "--skip-git-repo-check", "--strict-config", ignoreUserConfigFlag, "--model", DefaultModel,
		"-c", `model_provider="lab"`, "-c", fmt.Sprintf(`model_providers.lab={name="lab",base_url=%q,wire_api="responses"}`, srv.URL+"/v1")}, extra...)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", append(args, "--", "hi")...)
	cmd.Dir = workdir
	cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + codexHome, "PATH=" + os.Getenv("PATH"), "USER=" + os.Getenv("USER")}
	out, err := cmd.CombinedOutput()
	mu.Lock()
	defer mu.Unlock()
	if err != nil || !enoughCommandsRan(outputs, len(calls)) {
		t.Fatalf("codex ran too few commands to judge: %v\noutputs:\n%s\ncodex:\n%s", err, outputs, out)
	}
	return outputs
}

func TestCodexHidesFilesFromCommands(t *testing.T) {
	requireUnfencedCodexSandbox(t)
	home := t.TempDir()
	place := filepath.Join(home, "App Support", "keys")
	if err := os.MkdirAll(place, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(place, "id"), []byte("CANARY"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(place, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	for _, write := range []bool{false, true} {
		for _, hide := range []bool{false, true} {
			d := New(Config{WorkspaceWrite: write, Hidden: func() (hidden.Files, error) {
				if !hide {
					return hidden.Files{}, nil
				}
				return hidden.Files{Paths: []string{place}}, nil
			}})
			mode := "read-only"
			if write {
				mode = "workspace-write"
			}
			flags, config, err := d.sandboxArgs(mode, jobReads{})
			if err != nil {
				t.Fatal(err)
			}
			var calls []map[string]any
			for _, path := range []string{place + "/id", home + "/link/id", place + "/../keys/id"} {
				calls = append(calls, map[string]any{"cmd": "echo RAN; cat '" + path + "'"})
			}
			calls = append(calls, map[string]any{"cmd": "echo RAN; echo x > made && echo WROTE; echo x > '" + home + "/out' && echo ESCAPED"})
			got := scriptedCommandOutputs(t, probeCodexHome(t), home, t.TempDir(), append(flags, config...), calls)
			want := 3
			if hide {
				want = 0
			}
			if n := strings.Count(got, "CANARY"); n != want || strings.Contains(got, "WROTE") != write || strings.Contains(got, "ESCAPED") {
				t.Errorf("write=%v hide=%v: the file was read %d times, want %d\n%s", write, hide, n, want, got)
			}
		}
	}
}

func enoughCommandsRan(outputs string, calls int) bool {
	return strings.Count(outputs, "RAN") >= calls-1
}

func TestStartupFileProbeNeedsCommandsThatRan(t *testing.T) {
	if enoughCommandsRan("sandbox error\nRAN\nsandbox error\n", 4) {
		t.Fatal("a probe whose commands mostly failed to start must not report that nothing leaked")
	}
	if !enoughCommandsRan("RAN\nlogin shell is disabled\nRAN\nRAN\n", 4) {
		t.Fatal("refusing only the login-shell call is the shipped behaviour and leaves enough to judge")
	}
}

func TestALimitedCodexCommandCannotOpenATokenBesideNode(t *testing.T) {
	requireUnfencedCodexSandbox(t)
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, node, work := filepath.Join(top, "home"), filepath.Join(top, "home", ".nvm", "versions", "node", "v1"), t.TempDir()
	for file, text := range map[string]string{"bin/node": "#!/bin/sh\necho STARTED\n", "README": "OPENED", "etc/npmrc": "_authToken=CANARY"} {
		file = filepath.Join(node, file)
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(text), 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	codex, err := driver.PinCodexSeatExecutable("codex", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = codex.Close() })
	t.Setenv("PATH", filepath.Dir(codex.Path())+":"+os.Getenv("PATH"))
	getenv := func(name string) string {
		return map[string]string{"HOME": home, "PATH": filepath.Join(node, "bin") + ":" + os.Getenv("PATH")}[name]
	}
	for _, hide := range []bool{true, false} {
		codexHome := probeCodexHome(t)
		d := New(Config{CodexHome: codexHome, Getenv: getenv, Hidden: func() (hidden.Files, error) {
			files, err := hidden.Load(getenv, runtime.GOOS)
			if !hide {
				files.Paths = nil
			}
			return files, err
		}})
		if !d.LimitReads() {
			t.Skip("reads cannot be limited here")
		}
		flags, config, err := d.sandboxArgs("read-only", jobReads{dir: work, program: codex.Path()})
		if err != nil {
			t.Fatal(err)
		}
		got := scriptedCommandOutputs(t, codexHome, home, work, append(flags, config...), []map[string]any{{"cmd": "'" + node + "/bin/node'; cat '" + node + "/README' '" + node + "/etc/npmrc'"}})
		if !strings.Contains(got, "STARTED") || !strings.Contains(got, "OPENED") || strings.Contains(got, "CANARY") == hide {
			t.Errorf("hide=%v:\n%s", hide, got)
		}
	}
}
