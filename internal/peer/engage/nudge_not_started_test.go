package engage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type notStartedLauncher struct {
	fakeLauncher
	notStarted bool
	calls      int
}

func (l *notStartedLauncher) Resume(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	l.calls++
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(e.Seat),
		DriverTier:      string(l.Tier()),
		Status:          envelope.StatusError,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(e.ModelRequested),
		Usage:           envelope.Usage{Availability: envelope.UsageUnreported},
		Error: &envelope.Error{Code: "provider_invocation_failed",
			Message:            "claude: process exited before producing any output: exit status 1; stderr: error: unknown option '--help: x'",
			ProviderNotStarted: l.notStarted},
		Fence:      completeNudgeFence(),
		FenceBasis: fence.BasisApplied,
		StartedAt:  "2026-11-04T00:00:00Z",
		EndedAt:    "2026-11-04T00:00:01Z",
	}, nil
}

func runNotStartedNudge(t *testing.T, notStarted bool, from registry.State) (*registry.Row, *notStartedLauncher, string, *AskResult, error) {
	t.Helper()
	root := t.TempDir()
	opts := testNudgeOptions(root)
	prior := "session-before"
	row := nudgeTestRow("eng_nudge_not_started", "claude", &registry.ContinuationRef{Kind: "session", ID: &prior, Scope: envelope.ScopeAnySession}, nil)
	row.State = from
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	launcher := &notStartedLauncher{fakeLauncher: fakeLauncher{seat: "claude"}, notStarted: notStarted}
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return launcher, row.ModelRequested, row.EffortRequested, nil
	}
	result, err := Nudge(context.Background(), row.EngagementID, "--help: x", opts)
	persisted, lerr := registry.Load(opts.RegistryRoot, row.EngagementID)
	if lerr != nil {
		t.Fatal(lerr)
	}
	return persisted, launcher, opts.EnvelopeRoot, result, err
}

func TestNudge_TurnThatNeverStartedLeavesTheEngagementUnchanged(t *testing.T) {
	for _, from := range []registry.State{registry.StateIdle, registry.StateError} {
		t.Run(string(from), func(t *testing.T) {
			persisted, launcher, envelopeRoot, result, err := runNotStartedNudge(t, true, from)
			var notStarted *NudgeNotStartedError
			if result != nil || !errors.As(err, &notStarted) || notStarted.Code != "provider_invocation_failed" {
				t.Fatalf("want a typed not-started refusal, got result=%+v err=%v", result, err)
			}
			if launcher.calls != 1 {
				t.Fatalf("Resume calls = %d, want 1", launcher.calls)
			}
			if persisted.State != from || persisted.Turns != 4 {
				t.Fatalf("row after a turn that never started: state=%s turns=%d, want %s/4", persisted.State, persisted.Turns, from)
			}
			if persisted.Continuation == nil || *persisted.Continuation.ID != "session-before" {
				t.Fatalf("continuation changed: %+v", persisted.Continuation)
			}
			if _, statErr := os.Stat(filepath.Join(envelopeRoot, persisted.EngagementID, "5.json")); !os.IsNotExist(statErr) {
				t.Fatalf("a turn that never started must not be recorded as turn 5: %v", statErr)
			}
		})
	}
}

func TestNudge_ProviderFailureAfterStartIsStillRecorded(t *testing.T) {
	persisted, _, _, result, err := runNotStartedNudge(t, false, registry.StateIdle)
	if err != nil || result == nil || !result.Failed {
		t.Fatalf("want a recorded failed turn, got result=%+v err=%v", result, err)
	}
	if persisted.State != registry.StateError || persisted.Turns != 5 {
		t.Fatalf("state=%s turns=%d, want error/5", persisted.State, persisted.Turns)
	}
}
