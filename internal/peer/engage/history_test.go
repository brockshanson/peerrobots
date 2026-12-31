package engage

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type historyLauncher struct {
	*projectLauncher
	logs []string
}

func (l *historyLauncher) read(e *driver.Engagement) {
	out, err := exec.Command("git", "--git-dir", filepath.Join(*e.Workdir, historyFolder), "log", "-p").CombinedOutput()
	if err != nil {
		out = []byte("none")
	}
	l.logs = append(l.logs, string(out))
}

func (l *historyLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.read(e)
	return l.projectLauncher.Invoke(ctx, e, brief)
}

func (l *historyLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	l.read(e)
	return l.projectLauncher.Resume(ctx, e, msg)
}

func TestAnAskReadsACopyOfAClosedHistory(t *testing.T) {
	repo := projectRepo(t)
	for _, args := range [][]string{{"add", "-Af", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "all"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	for name, tc := range map[string]struct {
		commands, broken bool
		said             string
	}{
		"an agent with commands":    {commands: true, said: "gets a copy of the Git history without credential files, because a commit holds \".env\""},
		"an agent without commands": {said: "Git history is closed to this ask"},
		"no copy can be made":       {commands: true, broken: true, said: "Git history stays closed to this ask"},
	} {
		t.Run(name, func(t *testing.T) {
			opts := testOpts(t, "question")
			var stderr bytes.Buffer
			opts.Stderr, opts.ProjectDir = &stderr, repo
			opts.BudgetGetenv = policyEnv(t, map[string]string{"read": "project"})
			l := &historyLauncher{projectLauncher: &projectLauncher{roleLauncher: newRoleLauncher(t)}}
			l.reach.RunsCommands = tc.commands
			minted, err := MintAsk(opts, l)
			if err != nil {
				t.Fatal(err)
			}
			row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.broken {
				if err := os.Rename(filepath.Join(repo, ".git", "objects"), filepath.Join(repo, ".git", "away")); err != nil {
					t.Fatal(err)
				}
				defer os.Rename(filepath.Join(repo, ".git", "away"), filepath.Join(repo, ".git", "objects"))
			}
			left := filepath.Join(filepath.Dir(*row.Workdir), "eng_unknown", historyFolder)
			if err := os.MkdirAll(left, 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := ResumeAsk(context.Background(), minted.EngagementID, opts, l); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(stderr.String(), tc.said) {
				t.Errorf("peer said %q, want %q", stderr.String(), tc.said)
			}
			before := "before"
			if _, err := registry.Update(opts.RegistryRoot, minted.EngagementID, func(row *registry.Row) error {
				row.Continuation = &registry.ContinuationRef{Kind: "conversation", ID: &before, Scope: envelope.ScopeAnySession}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			nudge := testNudgeOptions(t.TempDir())
			nudge.RegistryRoot, nudge.BlobRoot, nudge.Getenv = opts.RegistryRoot, opts.BlobRoot, opts.BudgetGetenv
			nudge.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return l, model, effort, nil
			}
			if _, err := Nudge(context.Background(), minted.EngagementID, "more", nudge); err != nil {
				t.Fatal(err)
			}
			if len(l.logs) != 2 {
				t.Fatalf("%d turns", len(l.logs))
			}
			for i, log := range l.logs {
				if got := strings.Contains(log, "main.go") && strings.Contains(log, "peer hides this file"); got != (tc.commands && !tc.broken) {
					t.Errorf("turn %d read %q", i+1, log)
				}
			}
			copies, _ := filepath.Glob(filepath.Join(filepath.Dir(*row.Workdir), "*", historyFolder))
			if len(copies) != 1 || copies[0] != left {
				t.Errorf("left after the turns: %v", copies)
			}
			ended := filepath.Join(*row.Workdir, historyFolder)
			if err := os.MkdirAll(ended, 0o700); err != nil {
				t.Fatal(err)
			}
			setState := func(state registry.State) {
				if _, err := registry.Update(opts.RegistryRoot, row.EngagementID, func(r *registry.Row) error { r.State = state; return nil }); err != nil {
					t.Fatal(err)
				}
				sweepHistory(opts.RegistryRoot, filepath.Dir(*row.Workdir))
			}
			setState(registry.StateInvoking)
			if _, err := os.Stat(ended); err != nil {
				t.Errorf("a running ask lost its copy: %v", err)
			}
			setState(registry.StateIdle)
			if _, err := os.Stat(ended); err == nil {
				t.Error("a stopped ask's copy stays")
			}
		})
	}
}
