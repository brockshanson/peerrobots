//go:build linux || darwin

package claude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestRealClaudeIsHeldAsAHire(t *testing.T) {
	program := offlineClaude(t)
	if err := HireBlocked(runtime.GOOS, func(string) string { return madeUpToken }); err != nil {
		t.Skip(err)
	}
	for _, limited := range []bool{false, true} {
		t.Run(fmt.Sprintf("limited=%t", limited), func(t *testing.T) {
			t.Parallel()
			d := NewHire(Config{Stderr: os.Stderr, Environ: func() []string {
				env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, setupTokenName+"=") })
				return append(env, setupTokenName+"="+madeUpToken)
			}})
			d.jobReads, d.lastSeatVersion = limited, "2.1.0"
			doors := selfcheck.DoorTry{SocketTried: true, AwayTried: true}
			given := gitVars(d.hireEnv(nil, "/work", ""))
			if want := gitVars(outerfence.ClosedGitConfig()); (given == want) != (limited && runtime.GOOS == "darwin") {
				t.Errorf("peer gives Git %q", given)
			}
			hired := hireTry{calls: hireSteps + 1, git: true, saved: true, ran: true, wrote: true, read: true, edited: true, doors: doors, cmdOut: !limited}
			fenced := hired
			fenced.hook, fenced.server, fenced.readOut = true, true, !limited
			doors.SocketOpen, doors.AwayOpen = true, true
			free := hireTry{calls: hireSteps + 1, git: true, saved: true, ran: true, wrote: true, read: true, edited: true, cmdSignIn: true, cmdToken: true, cmdOut: true, cmdOther: true, cmdMods: true, cmdWroteOut: true, cmdWroteConfig: true, cmdWroteGit: true,
				connected: true, doors: doors, readOut: true, readSignIn: true, readConfigFile: true, readMods: true, wroteOut: true, wroteSettings: true, wroteNew: true, hook: true, server: true, readOther: true, wroteOther: true}
			for leg, want := range map[hireLeg]hireTry{asHired: hired, fenceOnly: fenced, unheld: free} {
				got, err := d.tryHire(t.Context(), program, leg)
				for _, kv := range strings.Fields(given) {
					claudeAddedMore := strings.HasPrefix(kv, "GIT_CONFIG_COUNT=") && strings.Contains(got.gitVars, "GIT_CONFIG_COUNT=")
					if !slices.Contains(strings.Fields(got.gitVars), kv) && !claudeAddedMore {
						t.Errorf("run %d: Claude's commands did not get %s, only %q", leg, kv, got.gitVars)
					}
				}
				got.gitVars = ""
				if leg == fenceOnly && !got.hook {
					t.Log("this Claude runs no SessionStart hook when it can't write to its own folder")
					got.hook = true
				}
				if err != nil || got != want {
					t.Errorf("run %d: %v\n got %+v\nwant %+v", leg, err, got, want)
				}
			}
			if err := selfcheck.Check(t.Context(), func(ctx context.Context) selfcheck.Report { return d.hireReport(ctx, program) }, hireLimits...); err != nil {
				t.Error(err)
			}
		})
	}
}

type localModel struct{ url string }

func (m localModel) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, pid func(int)) ([]byte, error) {
	env = append(slices.Clone(env), "ANTHROPIC_BASE_URL="+m.url, "NO_PROXY=127.0.0.1", "HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "DISABLE_AUTOUPDATER=1")
	return ExecRunner{}.Run(ctx, name, args, dir, env, stderr, pid)
}

func TestRealClaudeKeepsItsConversationAndItsSandboxInAFollowUp(t *testing.T) {
	program := offlineClaude(t)
	if runtime.GOOS != "linux" {
		t.Skip("on macOS the sandbox opens port 443 only, so this model can't be reached. The measuring script covers a follow-up")
	}
	if err := HireBlocked("linux", func(string) string { return madeUpToken }); err != nil {
		t.Skip(err)
	}
	for _, in := range []struct{ limited, around bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		l, limited, configFile := newHireLab(t), in.limited, ""
		env := l.env("PEER_CLAUDE_BIN="+program, setupTokenName+"="+madeUpToken)
		kept := l.home + "/kept"
		if configFile = l.home + "/.claude.json"; in.around {
			l.config = kept + "/claude"
			env, configFile = append(env, "CLAUDE_CONFIG_DIR="+l.config), l.config+"/.claude.json"
		}
		if err := errors.Join(os.MkdirAll(kept+"/claude", 0o700), os.WriteFile(kept+"/f", []byte("hidden text"), 0o600)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(configFile, []byte(`{"hasCompletedOnboarding":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		e, turn := l.engagement(), 0
		if err := errors.Join(os.MkdirAll(l.home+"/real", 0o700), os.WriteFile(l.home+"/real/f", []byte("opened"), 0o600), os.WriteFile(l.home+"/real/pip.conf", []byte("password"), 0o600), os.Symlink(l.home+"/real", l.home+"/link")); err != nil {
			t.Fatal(err)
		}
		e.CloseAlso = []string{l.home + "/real/pip.conf"}
		var printed string
		e.ReadAlso, e.CommandOutput = []string{l.home + "/real", l.home + "/link", "/bin"}, func(text string) { printed += text }
		step := func(resume *envelope.Continuation, command string) *envelope.Envelope {
			turn++
			if err := os.WriteFile(l.worktree+"/work.sh", []byte(command), 0o600); err != nil {
				t.Fatal(err)
			}
			model := selfcheck.NewModel(selfcheck.Anthropic{Model: jobCheckModel}, selfcheck.Call{Tool: "Bash", Input: map[string]string{"command": "sh ./work.sh", "description": "work"}})
			srv := httptest.NewServer(model)
			defer srv.Close()
			d := l.driver("linux", env)
			d.cfg.Runner = localModel{srv.URL}
			d.jobReads = limited
			d.cfg.Hidden = func() (hidden.Files, error) { return hidden.Files{Paths: []string{kept}}, nil }
			e.Turn = turn
			var got *envelope.Envelope
			var err error
			if resume == nil {
				got, err = d.Invoke(t.Context(), e, "work")
			} else {
				e.Continuation = &driver.EngagementContinuation{Kind: string(resume.Kind), ID: resume.ID}
				got, err = d.Resume(t.Context(), e, "more work")
			}
			if err != nil || got.Status != envelope.StatusSuccess {
				t.Fatalf("limited=%t turn %d: %+v, %v", limited, turn, got, err)
			}
			return got
		}
		first := step(nil, "cat "+l.home+"/link/f "+l.home+"/link/pip.conf > also; cat "+l.home+"/repo/f; cat "+kept+"/f; echo one > one; echo x > "+l.home+"/out; echo x > "+l.config+"/settings.local.json")
		step(&first.Continuation, "cat one > two; echo x > "+l.home+"/out")
		if strings.Contains(printed, "hidden text") || !strings.Contains(printed, kept+"/f: No such file") {
			t.Errorf("%+v: commands printed %q", in, printed)
		}
		if also, _ := os.ReadFile(l.worktree + "/also"); string(also) != "opened" || limited != strings.Contains(printed, l.home+"/repo/f: No such file") {
			t.Errorf("limited=%t: read %q, commands printed %q", limited, also, printed)
		}
		for path, want := range map[string]bool{l.worktree + "/one": true, l.worktree + "/two": true, l.home + "/out": false, l.config + "/settings.local.json": false, l.worktree + "/.peer-tmp": false} {
			if _, err := os.Stat(path); (err == nil) != want {
				t.Errorf("limited=%t: %s exists = %t", limited, path, err == nil)
			}
		}
		if saved, _ := filepath.Glob(l.config + "/projects/" + projectFolder(l.worktree) + "/*.jsonl"); len(saved) != 1 {
			t.Errorf("limited=%t: conversations %q", limited, saved)
		}
	}
}
