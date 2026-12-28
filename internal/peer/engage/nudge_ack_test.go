package engage

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type failingResumeLauncher struct{ *fakeLauncher }

func (l failingResumeLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(e.Seat),
		Status:          envelope.StatusError,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
		Usage:           envelope.UnreportedUsage(),
		Error:           &envelope.Error{Code: "provider_error", Message: "second turn failed"},
	}, nil
}

func TestNudge_ClearsAcknowledgementForTheNewTurn(t *testing.T) {
	opts := testOpts(t, "first turn")
	conv := "conv-1"
	launcher := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.Continuation{Kind: "session", ID: &conv, Scope: envelope.ScopeAnySession},
		Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
		Usage:           envelope.UnreportedUsage(),
	}}
	res, err := Ask(context.Background(), opts, launcher)
	if err != nil || res.Failed {
		t.Fatalf("Ask: failed=%v err=%v", res != nil && res.Failed, err)
	}
	stamp := "2026-11-07T00:00:00Z"
	if _, err := registry.Update(opts.RegistryRoot, res.EngagementID, func(r *registry.Row) error {
		r.HarvestedAt = &stamp
		return nil
	}); err != nil {
		t.Fatalf("ack: %v", err)
	}

	_, nerr := Nudge(context.Background(), res.EngagementID, "try again", NudgeOptions{
		RegistryRoot: opts.RegistryRoot,
		BlobRoot:     opts.BlobRoot,
		EnvelopeRoot: opts.EnvelopeRoot,
		LogDir:       opts.LogDir,
		Stderr:       io.Discard,
		ResolveLauncher: func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
			return failingResumeLauncher{launcher}, "gpt-5.6-terra", "", nil
		},
	})
	if nerr != nil {
		t.Fatalf("Nudge: %v", nerr)
	}
	row, err := registry.Load(opts.RegistryRoot, res.EngagementID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if row.State != registry.StateError {
		t.Fatalf("state after failing nudge = %s, want error", row.State)
	}
	if row.HarvestedAt != nil {
		t.Fatalf("a new failed turn kept the earlier acknowledgement %q; it would be hidden from needs-you", *row.HarvestedAt)
	}
}

func TestNudge_RefusesReapedHireAndPendingElection(t *testing.T) {
	conv := "conv-1"
	cont := &registry.ContinuationRef{Kind: "session", ID: &conv, Scope: envelope.ScopeAnySession}
	resolve := func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return failingResumeLauncher{&fakeLauncher{seat: "codex"}}, "m", "", nil
	}

	t.Run("reaped worktree", func(t *testing.T) {
		opts := testNudgeOptions(t.TempDir())
		opts.ResolveLauncher = resolve
		row := nudgeTestRow("eng_reaped", "codex", cont, nil)
		row.Verb = "hire"
		row.Workdir = nil
		if err := registry.Create(opts.RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
		_, err := Nudge(context.Background(), row.EngagementID, "again", opts)
		var adm *NudgeAdmissionError
		if !errors.As(err, &adm) || adm.Reason != "workdir_missing" {
			t.Fatalf("Nudge on a reaped hire = %v, want workdir_missing refusal", err)
		}
	})

	t.Run("election pending", func(t *testing.T) {
		opts := testNudgeOptions(t.TempDir())
		opts.ResolveLauncher = resolve
		parent := nudgeTestRow("eng_parent", "codex", nil, nil)
		parent.State = registry.StateInvoking
		parent.FenceBasis = "no_invocation"
		if err := registry.Create(opts.RegistryRoot, parent); err != nil {
			t.Fatal(err)
		}
		voice := nudgeTestRow("eng_voice", "codex", cont, nil)
		voice.Verb = "hire"
		voice.State = registry.StateError
		pid := parent.EngagementID
		voice.ParentEngagementID = &pid
		if err := registry.Create(opts.RegistryRoot, voice); err != nil {
			t.Fatal(err)
		}
		_, err := Nudge(context.Background(), voice.EngagementID, "again", opts)
		var adm *NudgeAdmissionError
		if !errors.As(err, &adm) || adm.Reason != "election_pending" {
			t.Fatalf("Nudge on a voice mid-election = %v, want election_pending refusal", err)
		}
		row, _ := registry.Load(opts.RegistryRoot, voice.EngagementID)
		if row.State != registry.StateError {
			t.Fatalf("refused nudge moved the voice to %s", row.State)
		}
	})
}
