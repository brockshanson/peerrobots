package engage

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type blockingEchoLauncher struct {
	*fakeLauncher
	started  chan driver.Engagement
	release  chan struct{}
	sentinel string
}

func (l *blockingEchoLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	copy := *e
	if err := os.WriteFile(l.sentinel, []byte(e.EngagementID), 0o644); err != nil {
		return nil, err
	}
	select {
	case l.started <- copy:
	default:
		return nil, fmt.Errorf("test launcher invoked twice")
	}
	select {
	case <-l.release:
		return l.fakeLauncher.Invoke(ctx, e, brief)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func shortLeaseStarter(base supervisor.Options) (*supervisor.Handle, *supervisor.Lease, error) {
	base.TTL = 2 * time.Second
	base.RenewInterval = 25 * time.Millisecond
	return supervisor.Start(base)
}

func TestAsk_LeaseBracket_IsLiveThenReleased(t *testing.T) {
	opts := testOpts(t, "stay silent until the test releases you")
	opts.startLease = shortLeaseStarter
	sentinel := filepath.Join(t.TempDir(), "provider-engagement-id")
	launcher := &blockingEchoLauncher{
		fakeLauncher: &fakeLauncher{
			seat: "codex",
			invokeEnv: &envelope.Envelope{
				EnvelopeVersion: envelope.Version,
				Seat:            "codex",
				DriverTier:      "process",
				Status:          envelope.StatusSuccess,
				Continuation:    envelope.NoneContinuation(),
				Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
				Usage:           envelope.UnreportedUsage(),
				Response:        &envelope.Response{SHA256: strings.Repeat("a", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
			},
		},
		started:  make(chan driver.Engagement, 1),
		release:  make(chan struct{}),
		sentinel: sentinel,
	}

	type outcome struct {
		result *AskResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := Ask(context.Background(), opts, launcher)
		done <- outcome{result, err}
	}()

	var received driver.Engagement
	select {
	case received = <-launcher.started:
	case <-time.After(2 * time.Second):
		t.Fatal("provider was never reached; a fast return without Invoke is not detachment")
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != received.EngagementID {
		t.Fatalf("provider sentinel=%q err=%v, want exact echoed engagement id %q", got, err, received.EngagementID)
	}

	deadline := time.Now().Add(2 * time.Second)
	var lease *supervisor.Lease
	for time.Now().Before(deadline) {
		lease, _ = supervisor.LoadLease(opts.RegistryRoot, received.EngagementID)
		if lease != nil && lease.RenewalCount >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if lease == nil || lease.RenewalCount < 2 {
		t.Fatalf("lease never renewed while provider was silent: %+v", lease)
	}
	expires, err := lease.ExpiresAt()
	if err != nil || !expires.After(time.Now()) {
		t.Fatalf("live silent provider has stale lease expiry=%v err=%v", expires, err)
	}
	row, err := registry.Load(opts.RegistryRoot, received.EngagementID)
	if err != nil || row.State != registry.StateInvoking {
		t.Fatalf("live silent row=%+v err=%v, want invoking", row, err)
	}

	close(launcher.release)
	select {
	case out := <-done:
		if out.err != nil || out.result == nil || out.result.Failed {
			t.Fatalf("Ask clean completion result=%+v err=%v", out.result, out.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Ask did not complete after provider release")
	}
	row, err = registry.Load(opts.RegistryRoot, received.EngagementID)
	if err != nil || row.State != registry.StateIdle {
		t.Fatalf("clean completion row=%+v err=%v, want idle", row, err)
	}
	if released, err := supervisor.LoadLease(opts.RegistryRoot, received.EngagementID); err != nil || released != nil {
		t.Fatalf("clean completion left a lease behind: lease=%+v err=%v", released, err)
	}
}

func TestAsk_FenceRefusalDoesNotStartLease(t *testing.T) {
	opts := testOpts(t, "refuse before provider")
	startedLease := false
	opts.startLease = func(base supervisor.Options) (*supervisor.Handle, *supervisor.Lease, error) {
		startedLease = true
		return supervisor.Start(base)
	}
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  fence.Violation{Slat: fence.SlatFS, Requested: "live", CeilingMode: "readonly"},
		fenceCeil: fence.DegenerateProfile(),
	}
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil || result == nil || !result.Refused {
		t.Fatalf("refusal result=%+v err=%v", result, err)
	}
	if startedLease {
		t.Fatal("fence refusal started a lease before any provider call")
	}
	if _, err := os.Stat(filepath.Join(opts.RegistryRoot, result.EngagementID+".lease.json")); !os.IsNotExist(err) {
		t.Fatalf("fence refusal left a lease sidecar: %v", err)
	}
}

type sessionTierLauncher struct{ *fakeLauncher }

func (l *sessionTierLauncher) Tier() driver.Tier { return driver.TierSession }

func TestAsk_SessionTierLeaseRefusalWarnsAndInvokes(t *testing.T) {
	opts := testOpts(t, "lease refusal is advisory")
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	launcher := &sessionTierLauncher{fakeLauncher: &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
			Usage:           envelope.UnreportedUsage(),
			Response:        &envelope.Response{SHA256: strings.Repeat("b", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
		},
	}}
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil || result == nil || result.Failed {
		t.Fatalf("session tier ask result=%+v err=%v", result, err)
	}
	if !strings.Contains(stderr.String(), "continuing unleased") {
		t.Fatalf("lease refusal warning missing from stderr: %q", stderr.String())
	}
	if lease, err := supervisor.LoadLease(opts.RegistryRoot, result.EngagementID); err != nil || lease != nil {
		t.Fatalf("session-tier refusal left a lease: lease=%+v err=%v", lease, err)
	}
}

// pidCapturingLauncher wraps fakeLauncher so its Invoke can assert, WHILE
// still inside Invoke — before startProviderLease's deferred Stop runs and
// best-effort removes the sidecar — that the provider pid callback wiring
// reached all the way through to a DURABLE lease write, not merely that a
// callback field got set somewhere in memory. This is the shape a real
// driver's Runner.Run has: it calls the pid callback synchronously, mid-
// Invoke, immediately after cmd.Start() succeeds.
type pidCapturingLauncher struct {
	*fakeLauncher
	t            *testing.T
	registryRoot string
	sawLeasePid  *int
}

func (l *pidCapturingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, err := l.fakeLauncher.Invoke(ctx, e, brief)
	lease, lerr := supervisor.LoadLease(l.registryRoot, e.EngagementID)
	if lerr != nil {
		l.t.Fatalf("LoadLease mid-Invoke: %v", lerr)
	}
	if lease != nil && lease.ProviderPid != nil {
		pid := *lease.ProviderPid
		l.sawLeasePid = &pid
	}
	return env, err
}

func TestAsk_ProviderPidCallback_WiredAndReachesLease(t *testing.T) {
	opts := testOpts(t, "capture my pid")
	opts.startLease = shortLeaseStarter
	base := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
		Usage:           envelope.UnreportedUsage(),
		Response:        &envelope.Response{SHA256: strings.Repeat("c", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
	}}
	launcher := &pidCapturingLauncher{fakeLauncher: base, t: t, registryRoot: opts.RegistryRoot}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil || result == nil || result.Failed {
		t.Fatalf("Ask result=%+v err=%v", result, err)
	}
	if !base.gotProviderPidCallback {
		t.Fatal("startProviderLease did not wire the pid callback on the ask path")
	}
	if launcher.sawLeasePid == nil {
		t.Fatal("lease never carried a provider_pid while Invoke was still running")
	}
	if *launcher.sawLeasePid != 424242 {
		t.Fatalf("lease.ProviderPid = %d, want 424242", *launcher.sawLeasePid)
	}
}

func TestHire_ProviderPidCallback_WiredAndReachesLease(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.startLease = shortLeaseStarter
	base := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
	launcher := &pidCapturingLauncher{fakeLauncher: base, t: t, registryRoot: opts.RegistryRoot}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if !base.gotProviderPidCallback {
		t.Fatal("startProviderLease did not wire the pid callback on the hire path")
	}
	if launcher.sawLeasePid == nil {
		t.Fatal("lease never carried a provider_pid while Invoke was still running")
	}
	if *launcher.sawLeasePid != 424242 {
		t.Fatalf("lease.ProviderPid = %d, want 424242", *launcher.sawLeasePid)
	}
	if len(result.Voices) != 1 || result.Voices[0].Failed {
		t.Fatalf("unexpected hire result: %+v", result)
	}
}
