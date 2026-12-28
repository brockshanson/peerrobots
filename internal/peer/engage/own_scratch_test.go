package engage

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type scratchRecorder struct {
	fakeLauncher
	seen []bool
}

func (r *scratchRecorder) PreflightSignIn(_ context.Context, e *driver.Engagement) error {
	r.seen = append(r.seen, e.OwnScratch)
	return nil
}

func (r *scratchRecorder) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	r.seen = append(r.seen, e.OwnScratch)
	return r.fakeLauncher.Invoke(ctx, e, brief)
}

func (r *scratchRecorder) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	r.seen = append(r.seen, e.OwnScratch)
	return r.fakeLauncher.Resume(ctx, e, msg)
}

func TestOnlyPeersOwnFolderIsMarkedAsScratch(t *testing.T) {
	for name, own := range map[string]bool{"scratch": true, "worktree": false} {
		t.Run(name, func(t *testing.T) {
			opts := testOpts(t, "hi")
			if !own {
				opts.Workdir = t.TempDir()
			}
			id := "conv-1"
			env := &envelope.Envelope{
				EnvelopeVersion: envelope.Version, Seat: "gemini", DriverTier: "process", Status: envelope.StatusSuccess,
				Continuation: envelope.Continuation{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession},
				Model:        envelope.UnverifiedModel("m"), Usage: envelope.Usage{Availability: envelope.UsageUnreported},
				StartedAt: "2026-12-24T00:00:00Z", EndedAt: "2026-12-24T00:00:01Z",
			}
			r := &scratchRecorder{fakeLauncher: fakeLauncher{seat: "gemini", invokeEnv: env, resumeEnv: env}}
			result, err := Ask(context.Background(), opts, r)
			if err != nil || result.Failed {
				t.Fatalf("Ask: %+v %v", result, err)
			}
			nudge := testNudgeOptions(t.TempDir())
			nudge.RegistryRoot, nudge.BlobRoot, nudge.EnvelopeRoot = opts.RegistryRoot, opts.BlobRoot, opts.EnvelopeRoot
			nudge.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return r, model, effort, nil
			}
			if _, err := Nudge(context.Background(), result.EngagementID, "again", nudge); err != nil {
				t.Fatal(err)
			}
			if len(r.seen) != 4 {
				t.Fatalf("saw %d calls, want sign-in and turn for the ask and its follow-up", len(r.seen))
			}
			for i, got := range r.seen {
				if got != own {
					t.Errorf("call %d: OwnScratch = %t, want %t", i, got, own)
				}
			}
		})
	}
	id := "eng_1"
	hire := filepath.Join("worktrees", id)
	if ownsScratch(&registry.Row{Verb: "hire", EngagementID: id, Workdir: &hire}) {
		t.Error("a hire's worktree is the user's branch, not peer's scratch folder")
	}
}
