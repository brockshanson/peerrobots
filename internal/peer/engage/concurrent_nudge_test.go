package engage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

type handoffLauncher struct {
	*echoResumeLauncher
	during func()
}

func (l *handoffLauncher) Resume(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if l.during != nil {
		l.during()
	}
	return l.echoResumeLauncher.Resume(ctx, e, brief)
}

func TestConcurrentNudgeLeaseHandoff(t *testing.T) {
	const id = "eng_nudge_handoff"
	proctest.Run(t, 2, func(dir string) {
		prior, work := "conversation-before", filepath.Join(dir, "work")
		row := nudgeTestRow(id, "gemini", &registry.ContinuationRef{
			Kind: "conversation", ID: &prior, Scope: envelope.ScopeAnySession,
		}, &work)
		if err := registry.Create(testNudgeOptions(dir).RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		opts := testNudgeOptions(p.Dir)
		opts.RunID = fmt.Sprintf("test-run-%d", p.Index)
		l := &handoffLauncher{echoResumeLauncher: &echoResumeLauncher{
			fakeLauncher: fakeLauncher{seat: "gemini", fsHonorOnly: true},
			nextID:       opts.RunID, response: filepath.Join(p.Dir, opts.RunID),
		}}
		opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
			return l, model, effort, nil
		}
		if p.Index == 0 {
			workerStopHook = func(string) { p.Barrier(); p.Barrier() }
			defer func() { workerStopHook = nil }()
		} else {
			p.Barrier()
			l.during = func() {
				p.Barrier()
				p.Barrier()
				got, err := supervisor.LoadLease(opts.RegistryRoot, id)
				if err != nil || got == nil || got.Pid != os.Getpid() {
					t.Fatalf("new turn lost its live lease: %+v, %v", got, err)
				}
			}
		}
		if result, err := Nudge(t.Context(), id, "follow up", opts); err != nil || result.Failed || result.Refused || l.calls != 1 {
			t.Fatalf("nudge %d: %v, %v", p.Index, result, err)
		}
		if p.Index == 0 {
			p.Barrier()
		}
	}, func(dir string) {
		opts := testNudgeOptions(dir)
		got, err := registry.Load(opts.RegistryRoot, id)
		if err != nil || got.Turns != 6 || got.State != registry.StateIdle {
			t.Fatalf("final registry: %+v, %v", got, err)
		}
		for _, turn := range []int{5, 6} {
			if _, err := envelope.ReadTurn(opts.EnvelopeRoot, id, turn); err != nil {
				t.Fatal(err)
			}
		}
		if l, err := supervisor.LoadLease(opts.RegistryRoot, id); err != nil || l != nil {
			t.Fatalf("successor release: %+v, %v", l, err)
		}
	})
}
