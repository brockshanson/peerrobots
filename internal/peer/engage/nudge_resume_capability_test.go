package engage

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	claudedriver "github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	geminidriver "github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

func resumeCapabilityInventory(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			out[rel] = "directory"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func buildNudgeProvider(t *testing.T, root, marker, body, answer string) string {
	t.Helper()
	source := fmt.Sprintf(`package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Print("1.3.0\n")
		return
	}
	_ = os.WriteFile(%q, []byte(strings.Join(args, "\n")+"\n"), 0o600)
	_ = os.WriteFile(%q, []byte("bounded resumed body"), 0o600)
	fmt.Print(%q)
}
`, marker, answer, body)
	sourcePath := filepath.Join(root, "native-provider.go")
	if err := os.WriteFile(sourcePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "fixture-provider")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := exec.Command("go", "build", "-o", binary, sourcePath)
	build.Env = os.Environ()
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build native nudge fixture: %v\n%s", err, output)
	}
	return binary
}

func TestNudgeProductionCapableDriversRemainResumable(t *testing.T) {
	for _, seat := range []string{"claude", "gemini", "codex"} {
		t.Run(seat, func(t *testing.T) {
			if bwrap, _ := exec.LookPath("bwrap"); seat == "gemini" && runtime.GOOS == "linux" {
				if err := outerfence.NestedBlocked(bwrap, "Gemini"); err != nil {
					t.Skip(err)
				}
				if bwrap != "" && exec.Command(bwrap, outerfence.LinuxBwrapArgv(nil, nil, "/bin/true")...).Run() != nil {
					t.Skip("bubblewrap cannot start here")
				}
			}
			root := t.TempDir()
			opts := testNudgeOptions(root)
			workdir := filepath.Join(root, "scratch", "eng_capable_"+seat)
			if err := os.MkdirAll(workdir, 0700); err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(root, "home")
			if err := os.MkdirAll(home, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PEERROBOTS_DIR", root)
			marker := filepath.Join(root, "provider-argv")
			handle, kind := "recorded-session", "session"
			body := `{"type":"system","subtype":"init","tools":["Glob","Grep","Read"],"session_id":"recorded-session"}` + "\n" +
				`{"type":"assistant","session_id":"recorded-session","message":{"model":"fixture-model","content":[{"type":"text","text":"bounded resumed body"}]}}` + "\n" +
				`{"type":"result","subtype":"success","is_error":false,"session_id":"recorded-session","result":"bounded resumed body"}` + "\n"
			if seat == "gemini" {
				kind = "conversation"
				saved := filepath.Join(root, "gemini-sessions", "eng_capable_gemini")
				if err := os.MkdirAll(saved, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(saved, handle+".db"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				body = `{"status":"SUCCESS","conversation_id":"recorded-session","response":"bounded resumed body"}` + "\n"
			}
			if seat == "codex" {
				kind = "thread"
				body = `{"type":"thread.started","thread_id":"resumed-session"}` + "\n" +
					`{"type":"turn.started"}` + "\n" +
					`{"type":"item.completed","item":{"type":"agent_message","text":"bounded resumed body"}}` + "\n" +
					`{"type":"turn.completed","usage":{}}` + "\n"
			}
			binary := buildNudgeProvider(t, root, marker, body, artifactPath(workdir, "eng_capable_"+seat))
			config := filepath.Join(root, "config")
			getenv := func(key string) string {
				switch key {
				case "HOME":
					return home
				case "XDG_CONFIG_HOME":
					return config
				case "PEER_AGY_BIN":
					return binary
				}
				return ""
			}
			paths, err := seatpaths.ConfigPath(getenv, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err = seatpaths.Write(paths, map[string]string{"claude": binary, "codex": binary}); err != nil {
				t.Fatal(err)
			}
			opts.Getenv = getenv
			opts.ResolveLauncher = func(s, model, effort string, env func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
				selected, resolved, resolvedEffort, err := askseat.ResolveLauncher(s, model, effort, env, stderr)
				if err != nil {
					return nil, "", "", err
				}
				switch s {
				case "claude":
					if _, ok := selected.(*claudedriver.Driver); !ok {
						return nil, "", "", fmt.Errorf("unexpected Claude selection %T", selected)
					}
					claude := claudedriver.New(claudedriver.Config{Getenv: env, Stderr: stderr, BlobRoot: opts.BlobRoot, Runner: claudedriver.ExecRunner{}})
					claude.SetSignInProbe(signedInPreflight)
					return claude, resolved, resolvedEffort, nil
				case "gemini":
					if _, ok := selected.(*geminidriver.Driver); !ok {
						return nil, "", "", fmt.Errorf("unexpected Gemini selection %T", selected)
					}
					return geminidriver.New(geminidriver.Config{Runner: geminidriver.ExecRunner{}, Getenv: env, Stderr: stderr, BlobRoot: opts.BlobRoot, AddDir: workdir, RealHome: home, WorkspaceWrite: true, NestProber: func() geminidriver.NestProbeResult { return geminidriver.NestProbeResult{} }, Environ: func() []string { return []string{"HOME=" + home, "PATH=/usr/bin:/bin"} }, SignInProbe: signedInPreflight}), resolved, resolvedEffort, nil
				case "codex":
					if _, ok := selected.(*codexdriver.Driver); !ok {
						return nil, "", "", fmt.Errorf("unexpected Codex selection %T", selected)
					}
					return codexdriver.New(codexdriver.Config{Runner: struct{ codexdriver.ExecRunner }{}, VersionProbe: testedCodex, Getenv: env, Stderr: stderr, BlobRoot: opts.BlobRoot, WorkspaceWrite: true, Environ: func() []string { return []string{"HOME=" + home, "PATH=/usr/bin:/bin"} }, SignInProbe: signedInPreflight}), resolved, resolvedEffort, nil
				}
				return nil, "", "", fmt.Errorf("unexpected seat %s", s)
			}
			row := nudgeTestRow("eng_capable_"+seat, seat, &registry.ContinuationRef{Kind: kind, ID: &handle, Scope: envelope.ScopeAnySession}, &workdir)
			row.ModelRequested = "fixture-model"
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			result, err := Nudge(context.Background(), row.EngagementID, "bounded follow-up", opts)
			if err != nil || result == nil || result.Failed || result.Refused {
				t.Fatalf("capable %s Resume failed: result=%+v err=%v", seat, result, err)
			}
			argv, err := os.ReadFile(marker)
			if err != nil || len(argv) == 0 {
				t.Fatalf("expected fixture provider argv, got %q err=%v", argv, err)
			}
			if seat == "codex" {
				gotArgs := strings.Fields(string(argv))
				if !containsArgsInOrder(gotArgs, "exec", "resume", handle) {
					t.Fatalf("codex nudge argv = %q, want exec … resume %q in order", argv, handle)
				}
				if runtime.GOOS != "windows" && !strings.Contains(string(argv), `permissions.peer={extends=":workspace"`) {
					t.Fatalf("codex nudge argv = %q, want the workspace permission profile", argv)
				}
				if !containsArgSequence(gotArgs, "--model", "fixture-model") {
					t.Fatalf("codex nudge argv = %q, want --model fixture-model", argv)
				}
			}
			after, err := registry.Load(opts.RegistryRoot, row.EngagementID)
			wantContinuation := handle
			if seat == "codex" {
				wantContinuation = "resumed-session"
			}
			if err != nil || after.State != registry.StateIdle || after.Turns != row.Turns+1 || after.Continuation == nil || after.Continuation.ID == nil || *after.Continuation.ID != wantContinuation {
				t.Fatalf("capable result custody: row=%+v err=%v", after, err)
			}
		})
	}
}

func containsArgsInOrder(args []string, want ...string) bool {
	for _, arg := range args {
		if len(want) == 0 {
			return true
		}
		if arg == want[0] {
			want = want[1:]
		}
	}
	return len(want) == 0
}

func containsArgSequence(args []string, want ...string) bool {
	if len(want) == 0 {
		return true
	}
	for start := 0; start+len(want) <= len(args); start++ {
		matched := true
		for offset, arg := range want {
			if args[start+offset] != arg {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
