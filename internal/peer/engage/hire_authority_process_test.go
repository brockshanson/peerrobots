package engage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type processConfig struct{ Repo, Registry, Worktree, Archive, Blob, Envelope, Log, ID, Counter, Ready, Go, BD, Mode string }

func appendH3Effect(path, line string) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	_, e = f.WriteString(line + "\n")
	return e
}

type h3ProcessLauncher struct {
	*fakeLauncher
	counter string
}

func (l *h3ProcessLauncher) Invoke(ctx context.Context, e *driver.Engagement, b string) (*envelope.Envelope, error) {
	if err := appendH3Effect(l.counter, "provider"); err != nil {
		return nil, err
	}
	if l.invokeEnv != nil {
		if e.Workdir == nil {
			return nil, errors.New("fixture missing worktree")
		}
		if err := os.WriteFile(filepath.Join(*e.Workdir, "process-work.txt"), []byte("fixture process work"), 0600); err != nil {
			return nil, err
		}
	}
	return l.fakeLauncher.Invoke(ctx, e, b)
}

type h3ProcessJudge struct{ counter string }

func (j h3ProcessJudge) Judge(context.Context, []gate.Candidate) (int, string, error) {
	if e := appendH3Effect(j.counter, "judge"); e != nil {
		return 0, "", e
	}
	return 0, "fixture judgment", nil
}
func TestH3ProcessBoundaryHelper(t *testing.T) {
	raw := os.Getenv("PEER_H3_FIXTURE")
	if raw == "" {
		return
	}
	var c processConfig
	if e := json.Unmarshal([]byte(raw), &c); e != nil {
		t.Fatal(e)
	}
	cfg := hireauth.Config{RepositoryRoot: c.Repo, RegistryRoot: c.Registry, WorktreeRoot: c.Worktree, ArchiveRoot: c.Archive, BlobRoot: c.Blob, EnvelopeRoot: c.Envelope, LogDir: c.Log, Dependencies: &hireauth.Dependencies{CleanRelease: func() bool { return true }, LookPath: func(string) (string, error) { return c.BD, nil }}}
	opts := HireOptions{MCPConfig: &cfg, RegistryRoot: c.Registry, WorktreeRoot: c.Worktree, ArchiveRoot: c.Archive, BlobRoot: c.Blob, EnvelopeRoot: c.Envelope, LogDir: c.Log, RepoRoot: c.Repo, SessionID: "fixture-session", RunID: "fixture-run", mcpJudge: h3ProcessJudge{c.Counter}, Stderr: os.Stderr}
	if e := os.WriteFile(filepath.Join(c.Ready, fmt.Sprint(os.Getpid())), nil, 0600); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, e := os.Stat(c.Go); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture barrier deadline")
		}
		time.Sleep(5 * time.Millisecond)
	}
	var err error
	switch c.Mode {
	case "voice":
		_, err = ResumeHire(context.Background(), c.ID, opts, &h3ProcessLauncher{&fakeLauncher{seat: "codex", invokeErr: errors.New("fixture failed")}, c.Counter})
	case "voice_success":
		var result *HireResult
		result, err = ResumeHire(context.Background(), c.ID, opts, &h3ProcessLauncher{&fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t), artifactContent: []byte("fixture process answer")}, c.Counter})
		if err == nil && (result == nil || len(result.Voices) != 1 || !result.Voices[0].Capture.Captured) {
			t.Fatal("process successful capture missing", result)
		}
	case "finish":
		_, err = FinishParent(context.Background(), opts, h3Events(t, opts), c.ID)
	default:
		t.Fatal("invalid helper mode")
	}
	if err != nil {
		fmt.Fprintln(os.Stdout, "FIXTURE_REFUSED", err)
		return
	}
	fmt.Fprintln(os.Stdout, "FIXTURE_COMPLETED")
}
func TestH3ActualProcessVoiceAndElectionExclusion(t *testing.T) {
	for _, mode := range []string{"voice", "voice_success", "finish"} {
		t.Run(mode, func(t *testing.T) {
			n := 1
			if mode == "finish" {
				n = 2
			}
			opts, res, _ := h3Mint(t, n)
			if n == 2 {
				h3Terminal(t, opts, res, 2)
			}
			root := t.TempDir()
			c := processConfig{Repo: opts.RepoRoot, Registry: opts.RegistryRoot, Worktree: opts.WorktreeRoot, Archive: opts.ArchiveRoot, Blob: opts.BlobRoot, Envelope: opts.EnvelopeRoot, Log: opts.LogDir, ID: res.EngagementID, Counter: filepath.Join(root, "effects"), Ready: filepath.Join(root, "ready"), Go: filepath.Join(root, "go"), Mode: mode}
			os.Mkdir(c.Ready, 0700)
			c.BD = fakecli.Install(t, root, "bd", fakecli.Config{Record: &fakecli.Record{Path: c.Counter, Append: true, Text: "ledger\n"}})
			raw, _ := json.Marshal(c)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			commands := []*exec.Cmd{}
			outputs := []*strings.Builder{}
			for i := 0; i < 2; i++ {
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestH3ProcessBoundaryHelper$", "-test.v")
				cmd.Env = append(os.Environ(), "PEER_H3_FIXTURE="+string(raw))
				out := &strings.Builder{}
				cmd.Stdout = out
				cmd.Stderr = out
				commands = append(commands, cmd)
				outputs = append(outputs, out)
				if e := cmd.Start(); e != nil {
					t.Fatal(e)
				}
			}
			deadline := time.Now().Add(10 * time.Second)
			for {
				a, e := os.ReadDir(c.Ready)
				if e == nil && len(a) == 2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("children did not reach fixture barrier")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if e := os.WriteFile(c.Go, nil, 0600); e != nil {
				t.Fatal(e)
			}
			for i, cmd := range commands {
				if e := cmd.Wait(); e != nil {
					t.Fatal(e, outputs[i].String())
				}
			}
			b, e := os.ReadFile(c.Counter)
			if e != nil {
				t.Fatal(e)
			}
			want := "provider"
			if mode == "finish" {
				want = "judge"
			}
			if strings.Count(string(b), want+"\n") != 1 {
				t.Fatal("actual separate-process attempt count", string(b), outputs[0].String(), outputs[1].String())
			}
			p, e := registry.Load(opts.RegistryRoot, res.EngagementID)
			if e != nil {
				t.Fatal(e)
			}
			if mode == "voice_success" {
				page, e := (resultread.Reader{RegistryRoot: opts.RegistryRoot, EnvelopeRoot: opts.EnvelopeRoot, BlobRoot: opts.BlobRoot}).ReadPage(resultread.PageQuery{Selection: resultread.Selection{ID: p.EngagementID, Turn: 1}, MaxBytes: 65536})
				if e != nil || !page.DigestVerified || page.Text != "fixture process answer" || p.State != registry.StateIdle {
					t.Fatal("process successful result/body", page, e)
				}
			}
			if mode == "voice" && p.State != registry.StateError {
				t.Fatal("voice custody", p.State)
			}
			if mode == "finish" && (p.State != registry.StateIdle || p.GateClaimedBy == nil) {
				t.Fatal("election custody", p.State)
			}
			t.Logf("two actual fixture processes, one %s effect; row=%s; raw effects=%q", want, p.State, string(b))
		})
	}
}
