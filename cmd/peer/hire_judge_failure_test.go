//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

type finishingLauncher struct {
	detachTestLauncher
	ids []string
}

func (l *finishingLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	l.ids = append(l.ids, e.EngagementID)
	if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte("done"), 0o600); err != nil {
		return nil, err
	}
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn, Seat: "codex", DriverTier: "process", Status: envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("m"), Usage: envelope.Usage{Availability: envelope.UsageUnreported},
		StartedAt: "2026-12-24T00:00:00Z", EndedAt: "2026-12-24T00:00:01Z",
	}, nil
}

func TestHireVoices_AFailedJudgeIsExplainedInTheTerminal(t *testing.T) {
	_, stdout, stderr, _ := briefHarness(t, true, "local change")
	launcher := &finishingLauncher{}
	resolveHireLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}
	bin := t.TempDir()
	script := "#!/bin/sh\ncat >/dev/null\necho '{\"type\":\"result\",\"is_error\":true,\"result\":\"Credit balance is too low\"}'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	hireWorkersHere(t)

	if code := runHire([]string{"codex", "local change", "--voices", "2"}, stdout, stderr); code != exitTransactionError {
		t.Fatalf("exit=%d: %s", code, readFile(t, stderr.Name()))
	}
	got := readFile(t, stderr.Name())
	want := append([]string{"Credit balance is too low", "peer hire harvest <id>", "peer hire land <id> --preview"}, launcher.ids...)
	if len(launcher.ids) != 2 || !containsAll(got, want...) {
		t.Fatalf("want %q in:\n%s", want, got)
	}
}

func TestCLIErrorKeepsAdviceThatFollowsTheCause(t *testing.T) {
	t.Setenv("PEER_DEBUG", "")
	cause := errors.New("exit status 1")
	advised := fmt.Errorf("determine installed Git version: %w; a hire needs Git 2.40 or newer", cause)
	if got := cliErrorMessage("", fmt.Errorf("engage: hire: %w", advised)); got != advised.Error() {
		t.Errorf("advice lost: %q", got)
	}
	if got := cliErrorMessage("", fmt.Errorf("engage: hire: %w", cause)); strings.Contains(got, "engage") {
		t.Errorf("internal prefix shown: %q", got)
	}
}
