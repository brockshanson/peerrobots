package engage

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type timedLauncher struct {
	*fakeLauncher
	silent bool
}

func (l timedLauncher) run(e *driver.Engagement) {
	l.providerPidCB(424242)
	if !l.silent {
		e.FirstOutput(time.Now())
		e.FirstOutput(time.Now().Add(time.Hour))
	}
}

func (l timedLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.run(e)
	return l.fakeLauncher.Invoke(ctx, e, brief)
}

func (l timedLauncher) Resume(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.run(e)
	return l.fakeLauncher.Resume(ctx, e, brief)
}

func onlyTiming(t *testing.T, root, id string) *registry.TurnTiming {
	t.Helper()
	row, err := registry.Load(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return row.Timing
}

func requireOrdered(t *testing.T, timing *registry.TurnTiming, turn int, stamps ...string) {
	t.Helper()
	if timing == nil || timing.Turn != turn {
		t.Fatalf("timing = %+v, want turn %d", timing, turn)
	}
	last := time.Time{}
	for i, stamp := range stamps {
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || at.Before(last) || time.Since(at) > time.Minute || time.Since(at) < -time.Second {
			t.Fatalf("stamp %d of %+v is out of order or not from this turn (%v)", i, timing, err)
		}
		last = at
	}
}

func TestAskRecordsItsProviderTimes(t *testing.T) {
	opts := testOpts(t, "time me")
	opts.startLease = shortLeaseStarter
	result, err := Ask(context.Background(), opts, timedLauncher{fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: firstOutputEnvelope(t)}})
	if err != nil {
		t.Fatal(err)
	}
	timing := onlyTiming(t, opts.RegistryRoot, result.EngagementID)
	requireOrdered(t, timing, 1, timing.StartedAt, timing.FirstOutputAt, timing.EndedAt)
}

func TestHireRecordsItsProviderTimes(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.startLease = shortLeaseStarter
	result, err := Hire(context.Background(), opts, timedLauncher{fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}})
	if err != nil {
		t.Fatal(err)
	}
	timing := onlyTiming(t, opts.RegistryRoot, result.Voices[0].EngagementID)
	requireOrdered(t, timing, 1, timing.StartedAt, timing.FirstOutputAt, timing.EndedAt)
}

func TestFailureBeforeOutputHasNoFirstOutputTime(t *testing.T) {
	opts := testOpts(t, "fail quietly")
	opts.startLease = shortLeaseStarter
	result, err := Ask(context.Background(), opts, timedLauncher{silent: true, fakeLauncher: &fakeLauncher{seat: "codex", invokeErr: io.ErrUnexpectedEOF}})
	if err != nil || !result.Failed {
		t.Fatalf("result = %+v err = %v, want a recorded failure", result, err)
	}
	timing := onlyTiming(t, opts.RegistryRoot, result.EngagementID)
	requireOrdered(t, timing, 1, timing.StartedAt, timing.EndedAt)
	if timing.FirstOutputAt != "" {
		t.Fatalf("first output = %q for a seat that said nothing", timing.FirstOutputAt)
	}
}

func TestNudgeReplacesThePreviousTurnsTimes(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	opts.startLease = shortLeaseStarter
	workdir, prior := filepath.Join(root, "worktree"), "conversation"
	row := nudgeTestRow("eng_nudge_timing", "gemini", &registry.ContinuationRef{Kind: "conversation", ID: &prior, Scope: envelope.ScopeAnySession}, &workdir)
	row.Timing = &registry.TurnTiming{Turn: row.Turns, StartedAt: "2026-01-01T00:00:00.000Z", FirstOutputAt: "2026-01-01T00:00:01.000Z", EndedAt: "2026-01-01T00:00:02.000Z"}
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	launcher := timedLauncher{silent: true, fakeLauncher: &fakeLauncher{seat: "gemini", fsHonorOnly: true, skipArtifactWrite: true, resumeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version, Status: envelope.StatusError, Continuation: envelope.NoneContinuation(),
		Model: envelope.UnverifiedModel("m"), Usage: envelope.UnreportedUsage(), Error: &envelope.Error{Code: "provider_failed", Message: "no"},
	}}}
	opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher, model, effort, nil
	}
	if _, err := Nudge(context.Background(), row.EngagementID, "again", opts); err != nil {
		t.Fatal(err)
	}
	timing := onlyTiming(t, opts.RegistryRoot, row.EngagementID)
	requireOrdered(t, timing, row.Turns+1, timing.StartedAt, timing.EndedAt)
	if timing.FirstOutputAt != "" {
		t.Fatalf("the earlier turn's first output survived the nudge: %+v", timing)
	}
}
