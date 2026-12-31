package engage

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestHireRefusesAnOldGitBeforeStartingTheSeat(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake git is a shell script")
	}
	repo := gitTestRepo(t)
	oldGitOnPath(t)

	opts := testHireOpts(t, repo)
	_, hireErr := Hire(context.Background(), opts, nil)
	_, mintErr := MintHire(context.Background(), opts, nil)
	for name, err := range map[string]error{"hire": hireErr, "detached hire": mintErr} {
		if err == nil || !strings.Contains(err.Error(), "nothing was started") || !strings.Contains(err.Error(), "2.39.5") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, made := range []string{opts.RegistryRoot, opts.WorktreeRoot, opts.LogDir} {
		if _, err := os.Stat(made); !os.IsNotExist(err) {
			t.Errorf("a refused hire created %s", made)
		}
	}
	t.Setenv("PEER_CAPTURE_LEGACY_GIT", "1")
	opts.BaseRef = "no-such-ref"
	if _, err := Hire(context.Background(), opts, nil); err == nil || strings.Contains(err.Error(), "2.39.5") {
		t.Errorf("the documented opt-in did not get past the Git check: %v", err)
	}
}

func oldGitOnPath(t *testing.T) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \" $* \" in *\" version \"*) echo 'git version 2.39.5'; exit;; esac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAHireThatContinuesRefusesAnOldGitBeforeStartingTheSeat(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake git is a shell script")
	}
	repo := gitTestRepo(t)
	opts := testHireOpts(t, repo)
	minted, err := MintHire(context.Background(), opts, &fakeLauncher{seat: driver.SeatID(opts.Seat)})
	if err != nil {
		t.Fatal(err)
	}
	nudgeOpts := testNudgeOptions(t.TempDir())
	nudgeOpts.RepoRoot = repo
	continuation := "conversation-before"
	row := nudgeTestRow("eng_nudge_old_git", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &continuation, Scope: envelope.ScopeAnySession}, nil)
	row.Verb = "hire"
	row.Workdir = &repo
	if err := registry.Create(nudgeOpts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	launcher := &echoResumeLauncher{response: filepath.Join(t.TempDir(), "answer"), fakeLauncher: fakeLauncher{seat: "codex"}}
	nudgeOpts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return launcher, "", "", nil
	}
	oldGitOnPath(t)

	_, err = Nudge(context.Background(), row.EngagementID, "follow up", nudgeOpts)
	var refused *NudgeNotStartedError
	if !errors.As(err, &refused) || refused.Code != "git_unsupported" || !strings.Contains(refused.Message, "2.39.5") {
		t.Errorf("nudge: %v", err)
	}
	if _, err := ResumeHire(context.Background(), minted.EngagementID, opts, launcher); err == nil || !strings.Contains(err.Error(), "the agent was not started") {
		t.Errorf("resumed hire: %v", err)
	}
	if launcher.calls != 0 || launcher.preflightCalls != 0 {
		t.Errorf("the seat was called %d times, checked %d times", launcher.calls, launcher.preflightCalls)
	}
}
