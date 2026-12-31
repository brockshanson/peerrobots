package engage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type echoResumeLauncher struct {
	fakeLauncher
	received *driver.Engagement
	calls    int
	nextID   string
	response string
}

type unsupportedResumeLauncher struct{ fakeLauncher }

func (unsupportedResumeLauncher) ResumeUnsupported() bool { return true }

func (l *echoResumeLauncher) Resume(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	l.calls++
	copy := *e
	l.received = &copy

	ref, err := blob.Write(filepath.Join(filepath.Dir(l.response), "blobs"), []byte(l.response))
	if err != nil {
		return nil, err
	}
	observed, source := e.ModelRequested, "test"
	return &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    e.EngagementID,
		Turn:            e.Turn,
		Seat:            string(e.Seat),
		DriverTier:      string(l.Tier()),
		Status:          envelope.StatusSuccess,
		Continuation: envelope.Continuation{
			Kind:  "conversation",
			ID:    &l.nextID,
			Scope: envelope.ScopeAnySession,
		},
		Model: envelope.Model{
			Requested:    e.ModelRequested,
			Observed:     &observed,
			Verification: envelope.Observed,
			Source:       &source,
		},
		Usage:      envelope.Usage{Availability: envelope.UsageUnreported},
		Response:   &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
		Fence:      completeNudgeFence(),
		FenceBasis: fence.BasisApplied,
		StartedAt:  "2026-08-11T00:00:00Z",
		EndedAt:    "2026-08-11T00:00:01Z",
	}, nil
}

func completeNudgeFence() fence.Profile {
	req := fence.MinimalRequest()
	profile := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		profile[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Honor}
	}
	return profile
}

func nudgeTestRow(id, seat string, continuation *registry.ContinuationRef, workdir *string) *registry.Row {
	if workdir == nil {
		w := filepath.Join(os.TempDir(), "nudge-test-worktree-"+id)
		workdir = &w
	}
	return &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion,
		EngagementID:            id,
		Name:                    "nudge-test",
		Verb:                    "ask",
		Seat:                    seat,
		DriverTier:              "process",
		Tenure:                  "resumable",
		Integration:             "none",
		State:                   registry.StateIdle,
		Fence:                   completeNudgeFence(),
		FenceBasis:              fence.BasisApplied,
		Continuation:            continuation,
		Workdir:                 workdir,
		Turns:                   4,
		ModelRequested:          "gemini-3.5-flash-low",
		CreatedAt:               "2026-08-11T00:00:00Z",
	}
}

func testNudgeOptions(root string) NudgeOptions {
	return NudgeOptions{
		RegistryRoot: filepath.Join(root, "registry"),
		// BlobRoot MUST be pinned under the test's own tempdir for the same
		// reason ask_test.go's testOpts pins ScratchRoot: the package-level
		// default (blob.DefaultRoot, ".peerrobots/blobs") is relative to
		// the process cwd, which under `go test` is this package's source
		// directory.
		BlobRoot:     filepath.Join(root, "blobs"),
		EnvelopeRoot: filepath.Join(root, "envelopes"),
		LogDir:       filepath.Join(root, "events"),
		SessionID:    "test-session",
		RunID:        "test-run",
		Getenv:       func(string) string { return "" },
		Stderr:       io.Discard,
	}
}

func TestNudge_EchoesPersistedWorkdirAndContinuationAndHarvests(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	workdir := filepath.Join(root, "persisted-worktree")
	priorID, nextID := "conversation-before", "conversation-after"
	row := nudgeTestRow("eng_nudge_echo", "gemini", &registry.ContinuationRef{
		Kind: "conversation", ID: &priorID, Scope: envelope.ScopeAnySession,
	}, &workdir)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}

	launcher := &echoResumeLauncher{
		fakeLauncher: fakeLauncher{seat: "gemini", fsHonorOnly: true},
		nextID:       nextID,
		response:     filepath.Join(root, "response text"),
	}
	opts.ResolveLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		if seat != row.Seat || model != row.ModelRequested {
			return nil, "", "", fmt.Errorf("resolver received seat=%q model=%q", seat, model)
		}
		return launcher, model, effort, nil
	}

	result, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if result.Failed || result.Refused {
		t.Fatalf("expected a harvested success, got failed=%v refused=%v", result.Failed, result.Refused)
	}
	if launcher.calls != 1 || launcher.received == nil {
		t.Fatalf("expected exactly one Resume call with an echoed engagement, calls=%d engagement=%+v", launcher.calls, launcher.received)
	}
	if launcher.received.Workdir == nil || *launcher.received.Workdir != workdir {
		t.Errorf("Resume Workdir = %+v, want persisted %q", launcher.received.Workdir, workdir)
	}
	if launcher.received.Continuation == nil || launcher.received.Continuation.ID == nil || *launcher.received.Continuation.ID != priorID {
		t.Errorf("Resume Continuation = %+v, want persisted %q", launcher.received.Continuation, priorID)
	}
	if launcher.received.EngagementID != row.EngagementID || launcher.received.Seat != driver.SeatID(row.Seat) || launcher.received.ModelRequested != row.ModelRequested || launcher.received.Turn != row.Turns+1 {
		t.Fatalf("Resume engagement = %+v, want row-derived identity, seat, model, and next turn", launcher.received)
	}

	persisted, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		t.Fatalf("load harvested row: %v", err)
	}
	if persisted.Continuation == nil || persisted.Continuation.ID == nil || *persisted.Continuation.ID != nextID {
		t.Fatalf("harvest did not persist the fake's refreshed continuation: %+v", persisted.Continuation)
	}
	if persisted.State != registry.StateIdle || persisted.Turns != 5 {
		t.Fatalf("harvested row state=%s turns=%d, want idle/5", persisted.State, persisted.Turns)
	}
}

func TestNudge_PreservesDriverFenceDowngradeInStoredResult(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	workdir := filepath.Join(root, "worktree")
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}
	priorID := "conversation-before"
	row := nudgeTestRow("eng_nudge_downgrade", "gemini", &registry.ContinuationRef{
		Kind: "conversation", ID: &priorID, Scope: envelope.ScopeAnySession,
	}, &workdir)
	row.FenceRequest = DefaultAskRequest()
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	messageRef, err := blob.Write(opts.BlobRoot, []byte("the driver response remains available"))
	if err != nil {
		t.Fatalf("write message response: %v", err)
	}
	launcher := &fakeLauncher{
		seat:            "gemini",
		artifactContent: []byte("untrusted artifact"),
		resumeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "gemini",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "conversation", ID: strPtr("conversation-after"), Scope: envelope.ScopeAnySession},
			Model:           envelope.UnverifiedModel(row.ModelRequested),
			Usage:           envelope.UnreportedUsage(),
			Response:        &envelope.Response{SHA256: messageRef.SHA256, Store: blob.StoreName, BlobPath: messageRef.Path, Bytes: messageRef.Bytes},
			Fence:           postRunHashDowngrade(row.FenceRequest),
			FenceBasis:      fence.BasisApplied,
			FenceDowngrade:  postRunHashDowngradeRecord(row.FenceRequest),
			StartedAt:       "2026-12-14T00:00:00Z",
			EndedAt:         "2026-12-14T00:00:01Z",
		},
	}
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return launcher, row.ModelRequested, "", nil
	}

	result, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	if err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if result.Failed || !fence.IsComplete(launcher.capturedResumeFence) || launcher.capturedResumeFence[fence.SlatFS].Enforcement != fence.Enforced {
		t.Fatalf("Resume must receive the complete preflight grant and preserve its response, got result=%+v fence=%+v", result, launcher.capturedResumeFence)
	}
	if result.Envelope.Response == nil {
		t.Fatal("downgraded nudge lost the provider response")
	}
	data, err := os.ReadFile(result.Envelope.Response.BlobPath)
	if err != nil || string(data) != "the driver response remains available" {
		t.Fatalf("nudge response = %q, %v; want driver message", data, err)
	}
	stored, err := readStoredEnvelope(opts.EnvelopeRoot, row.EngagementID, row.Turns+1)
	if err != nil {
		t.Fatalf("read stored envelope: %v", err)
	}
	if stored.Fence[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("stored fs fence = %q, want downgraded honor", stored.Fence[fence.SlatFS].Enforcement)
	}
	persisted, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil || persisted.Fence[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("persisted row = %+v, %v; want downgraded honor", persisted, err)
	}
	if persisted.PostRunFenceDowngrade == nil || persisted.PostRunFenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged {
		t.Fatalf("persisted row lost binary-identity taint: %+v", persisted.PostRunFenceDowngrade)
	}
	var captured map[string]interface{}
	for _, event := range readEvents(t, opts.LogDir) {
		if event["event_type"] == "engagement_captured" {
			captured, _ = event["data"].(map[string]interface{})
		}
	}
	if captured["artifact_contract"] != "not_applied" {
		t.Fatalf("nudge artifact contract = %v, want not_applied after downgrade", captured)
	}
	downgrade, _ := captured["fence_downgrade"].(map[string]interface{})
	if downgrade == nil || downgrade["reason"] != "binary_identity_changed" {
		t.Fatalf("capture omitted typed fence downgrade: %v", captured)
	}
	slats, _ := downgrade["slats"].([]interface{})
	if len(slats) != len(fence.AllSlats) {
		t.Fatalf("capture recorded %d downgraded slats, want %d: %v", len(slats), len(fence.AllSlats), captured)
	}
}

func TestNudge_SignInPreflightLeavesTheEngagementUnchanged(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	continuation := "conversation-before"
	row := nudgeTestRow("eng_nudge_signin", "gemini", &registry.ContinuationRef{
		Kind: "conversation", ID: &continuation, Scope: envelope.ScopeAnySession,
	}, nil)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	launcher := &echoResumeLauncher{fakeLauncher: fakeLauncher{
		seat: "gemini", fsHonorOnly: true, preflightErr: errors.New("fixture signed out"),
	}}
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return launcher, row.ModelRequested, row.EffortRequested, nil
	}

	result, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	var notStarted *NudgeNotStartedError
	if result != nil || !errors.As(err, &notStarted) || notStarted.Code != "sign_in_required" {
		t.Fatalf("Nudge = result=%+v err=%v, want typed sign-in refusal", result, err)
	}
	if launcher.preflightCalls != 1 || launcher.calls != 0 {
		t.Fatalf("preflight/Resume calls = %d/%d, want 1/0", launcher.preflightCalls, launcher.calls)
	}
	persisted, err := registry.Load(opts.RegistryRoot, row.EngagementID)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if persisted.State != registry.StateIdle || persisted.Turns != 4 {
		t.Fatalf("row state/turns = %s/%d, want idle/4", persisted.State, persisted.Turns)
	}
	if _, err := os.Stat(filepath.Join(opts.EnvelopeRoot, row.EngagementID, "5.json")); !os.IsNotExist(err) {
		t.Fatalf("sign-in preflight must not record a provider turn: %v", err)
	}
}

func TestNudge_NoContinuationFailsBeforeProvider(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	row := nudgeTestRow("eng_nudge_no_continuation", "gemini", nil, nil)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	resolverCalled := false
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		resolverCalled = true
		return nil, "", "", fmt.Errorf("resolver must not run")
	}

	_, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	if err == nil || !strings.Contains(err.Error(), "has no continuation to resume") {
		t.Fatalf("expected a loud missing-continuation error, got %v", err)
	}
	if resolverCalled {
		t.Fatal("missing continuation must fail before resolving or calling a provider")
	}
}

func TestNudge_UnknownSeatFailsBeforeProvider(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	continuation := "conversation-before"
	row := nudgeTestRow("eng_nudge_unknown_seat", "missing-seat", &registry.ContinuationRef{
		Kind: "conversation", ID: &continuation, Scope: envelope.ScopeAnySession,
	}, nil)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return nil, "", "", fmt.Errorf("unknown seat")
	}

	_, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	if err == nil || !strings.Contains(err.Error(), `resolve agent "missing-seat": unknown seat`) {
		t.Fatalf("expected a loud unknown-seat error, got %v", err)
	}
}

func TestNudge_UnsupportedResumeRefusesBeforeAdmission(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	continuation := "thread-before"
	row := nudgeTestRow("eng_nudge_codex", "codex", &registry.ContinuationRef{
		Kind: "thread", ID: &continuation, Scope: envelope.ScopeAnySession,
	}, nil)
	row.ModelRequested = "gpt-5.6-terra"
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	launcher := &unsupportedResumeLauncher{fakeLauncher: fakeLauncher{seat: "codex"}}
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return launcher, row.ModelRequested, row.EffortRequested, nil
	}

	before := resumeCapabilityInventory(t, root)
	result, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	var unsupported *NudgeResumeUnsupportedError
	if result != nil || !errors.As(err, &unsupported) || unsupported.EngagementID != row.EngagementID || unsupported.Seat != row.Seat {
		t.Fatalf("expected typed pre-admission Codex refusal, result=%+v err=%v", result, err)
	}
	after := resumeCapabilityInventory(t, root)
	if len(before) != len(after) {
		t.Fatal("unsupported Resume created durable effects")
	}
	for path, data := range before {
		if current, ok := after[path]; !ok || current != data {
			t.Fatalf("unsupported Resume changed durable state at %s", path)
		}
	}
}

func TestNudge_ResumeErrorReleasesLease(t *testing.T) {
	root := t.TempDir()
	opts := testNudgeOptions(root)
	continuation := "conversation-before"
	row := nudgeTestRow("eng_nudge_release_lease", "gemini", &registry.ContinuationRef{
		Kind: "conversation", ID: &continuation, Scope: envelope.ScopeAnySession,
	}, nil)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return &resumeErrorLauncher{fakeLauncher: fakeLauncher{seat: "gemini"}}, "gemini-test", "", nil
	}

	_, err := Nudge(context.Background(), row.EngagementID, "follow up", opts)
	if err == nil || !strings.Contains(err.Error(), "synthetic resume failure") {
		t.Fatalf("Nudge error=%v, want synthetic resume failure", err)
	}
	if lease, err := supervisor.LoadLease(opts.RegistryRoot, row.EngagementID); err != nil || lease != nil {
		t.Fatalf("resume error left lease=%+v err=%v", lease, err)
	}
}

type resumeErrorLauncher struct{ fakeLauncher }

func (l *resumeErrorLauncher) Resume(context.Context, *driver.Engagement, string) (*envelope.Envelope, error) {
	return nil, fmt.Errorf("synthetic resume failure")
}

func TestNudge_RefusesAConversationIDThatIsAFlag(t *testing.T) {
	opts := testNudgeOptions(t.TempDir())
	id := "--last"
	row := nudgeTestRow("eng_nudge_flag", "codex", &registry.ContinuationRef{Kind: "thread", ID: &id, Scope: envelope.ScopeAnySession}, nil)
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return nil, "", "", errors.New("the seat was about to start")
	}
	if _, err := Nudge(context.Background(), row.EngagementID, "follow up", opts); err == nil || !strings.Contains(err.Error(), "no continuation to resume") {
		t.Fatalf("Nudge = %v", err)
	}
}
