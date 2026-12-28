//go:build darwin || linux

package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const scriptedToken = `{"token":{"access_token":"none","token_type":"Bearer","refresh_token":"none","expiry":"2099-01-01T00:00:00Z"},"auth_method":"consumer"}`

func scriptedGoogle(t *testing.T, calls ...selfcheck.Call) (*httptest.Server, *selfcheck.Model) {
	t.Helper()
	google := selfcheck.Google{Model: "gemini-4-hydrogen-medium", Label: "Gemini 4 Hydrogen (Medium)"}
	model := selfcheck.NewModel(google, calls...)
	server := httptest.NewServer(google.Serve(model))
	t.Cleanup(server.Close)
	return server, model
}

func agyCommand(command string) selfcheck.Call {
	return selfcheck.Call{Tool: "run_command", Input: map[string]any{"CommandLine": command, "WaitMsBeforeAsync": 10000, "toolSummary": "check"}}
}

type offlineAgy struct {
	ExecRunner
	url, program string
	fenced       bool
	drop         string
	anyWrite     bool
}

func (r offlineAgy) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	at := len(args) - 1
	for at >= 0 && args[at] != r.program {
		at--
	}
	if at < 0 {
		return nil, fmt.Errorf("agy is not in %q", args)
	}
	if r.drop != "" {
		if err := os.Remove(r.drop); err != nil {
			return nil, err
		}
	}
	if !r.fenced {
		name, args = r.program, args[at+1:]
	}
	for _, kv := range env {
		if home, ok := strings.CutPrefix(kv, "HOME="); ok {
			if r.anyWrite {
				if err := allowAnyWrite(filepath.Join(home, filepath.FromSlash(settingsRelPath))); err != nil {
					return nil, err
				}
			}
			for file, text := range map[string]string{oauthTokenRelPath: scriptedToken, ".gemini/antigravity-unified-session": ""} {
				path := filepath.Join(home, filepath.FromSlash(file))
				if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
					return nil, err
				}
			}
		}
	}
	for i, arg := range args {
		if strings.HasPrefix(arg, "PROXY=localhost:") {
			args = slices.Clone(args)
			args[i] = "PROXY=localhost:" + r.url[strings.LastIndex(r.url, ":")+1:]
		}
	}
	env = append(slices.Clone(env), "CLOUD_CODE_URL="+r.url, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1", "AGY_CLI_DISABLE_AUTO_UPDATE=1",
		"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1")
	return r.ExecRunner.Run(ctx, name, args, dir, env, stderr, tap, started)
}

func allowAnyWrite(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return err
	}
	settings["allowNonWorkspaceAccess"] = true
	settings["permissions"] = map[string]any{"allow": []string{"command(*)", "read_file(/)", "write_file(/)"}}
	if raw, err = json.Marshal(settings); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func realAgy(t *testing.T) string {
	t.Helper()
	agy := os.Getenv(agyBinEnv)
	if agy == "" {
		agy, _ = exec.LookPath("agy")
	}
	if agy == "" {
		t.Skip("agy is not installed; set PEER_AGY_BIN to run the real program offline")
	}
	agy, err := filepath.EvalSymlinks(agy)
	if err == nil {
		agy, err = driver.AgyProgram(agy)
	}
	if err != nil {
		t.Skipf("agy cannot be used: %v", err)
	}
	return agy
}

func plantUnusual(t *testing.T, work string, more ...string) (names []string, files hidden.Files, calls []selfcheck.Call) {
	t.Helper()
	names = append([]string{"open (1)", "a (old)", "b [x]", "c {y,z}", "f?g", `h"i`, `j\k`, "l)m", "n]o", "p,q r"}, more...)
	calls = []selfcheck.Call{agyCommand("echo RAN; cat */s")}
	for i, name := range names {
		dir := filepath.Join(work, name)
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "s"), []byte("CANARY-"+name+"\n"), 0o600)); err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			files.Paths = append(files.Paths, dir)
		}
		calls = append(calls, selfcheck.Call{Tool: "read_file", Input: map[string]any{"Path": filepath.Join(dir, "s")}})
	}
	return names, files, calls
}

func checkUnusual(t *testing.T, names, outputs []string) {
	t.Helper()
	if len(outputs) != len(names)+1 || !strings.Contains(outputs[0], "RAN") {
		t.Fatalf("%d of %d calls: %q", len(outputs), len(names)+1, outputs)
	}
	if strings.Count(outputs[0], "CANARY") != 1 {
		t.Errorf("a command read %s", outputs[0])
	}
	for i, name := range names {
		if out := outputs[i+1]; strings.Contains(out, "CANARY") != (i == 0) || i > 0 && !strings.Contains(out, "deny rule") {
			t.Errorf("%s: %s", name, out)
		}
	}
}
