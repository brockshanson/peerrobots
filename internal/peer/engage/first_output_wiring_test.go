package engage

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type firstOutputCapturingLauncher struct {
	*fakeLauncher
	t            *testing.T
	registryRoot string
	sawAt        string
}

func (l *firstOutputCapturingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if e.FirstOutput == nil {
		l.t.Fatal("engagement did not carry the first-output callback")
	}
	at := time.Date(2026, 12, 8, 12, 0, 0, 123, time.UTC)
	e.FirstOutput(at)
	lease, err := supervisor.LoadLease(l.registryRoot, e.EngagementID)
	if err != nil {
		l.t.Fatalf("LoadLease mid-Invoke: %v", err)
	}
	if lease != nil {
		l.sawAt = lease.FirstOutputAt
	}
	return l.fakeLauncher.Invoke(ctx, e, brief)
}

func firstOutputEnvelope(t *testing.T) *envelope.Envelope {
	t.Helper()
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
		Usage:           envelope.UnreportedUsage(),
		Response:        &envelope.Response{SHA256: strings.Repeat("c", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
	}
}

func TestAskAndHireWireFirstOutputIntoTheLiveLease(t *testing.T) {
	t.Run("ask", func(t *testing.T) {
		opts := testOpts(t, "observe first output")
		opts.startLease = shortLeaseStarter
		launcher := &firstOutputCapturingLauncher{
			fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: firstOutputEnvelope(t)},
			t:            t, registryRoot: opts.RegistryRoot,
		}
		result, err := Ask(context.Background(), opts, launcher)
		if err != nil || result == nil || result.Failed {
			t.Fatalf("Ask result=%+v err=%v", result, err)
		}
		if launcher.sawAt == "" {
			t.Fatal("ask callback did not durably reach the live lease")
		}
	})

	t.Run("hire", func(t *testing.T) {
		repoRoot := gitTestRepo(t)
		opts := testHireOpts(t, repoRoot)
		opts.startLease = shortLeaseStarter
		launcher := &firstOutputCapturingLauncher{
			fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
			t:            t, registryRoot: opts.RegistryRoot,
		}
		result, err := Hire(context.Background(), opts, launcher)
		if err != nil {
			t.Fatalf("Hire: %v", err)
		}
		if len(result.Voices) != 1 || result.Voices[0].Failed || launcher.sawAt == "" {
			t.Fatalf("hire did not durably record first output: result=%+v first_output_at=%q", result, launcher.sawAt)
		}
	})
}
