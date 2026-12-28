package engage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type fakeLauncher struct {
	seat                driver.SeatID
	fenceErr            error
	fenceCeil           fence.Profile
	invokeEnv           *envelope.Envelope
	invokeErr           error
	resumeEnv           *envelope.Envelope
	resumeErr           error
	capturedBrief       string
	capturedWorkdir     *string
	capturedFence       fence.Profile
	capturedResumeFence fence.Profile
	skipArtifactWrite   bool
	artifactContent     []byte
	fsHonorOnly         bool

	gotProviderPidCallback bool
	providerPidCB          func(int)
	preflightErr           error
	preflightCalls         int
}

func signedInPreflight(context.Context, *driver.Engagement) error { return nil }

func (f *fakeLauncher) SetProviderPidCallback(cb func(pid int)) {
	f.gotProviderPidCallback = true
	f.providerPidCB = cb
}

func (f *fakeLauncher) Seat() driver.SeatID { return f.seat }
func (f *fakeLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (f *fakeLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}
func (f *fakeLauncher) Fence(req fence.Request) (fence.Profile, error) {
	if f.fenceErr != nil {
		return f.fenceCeil, f.fenceErr
	}
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, s := range fence.AllSlats {
		enforcement := fence.Honor
		if s == fence.SlatFS && !f.fsHonorOnly {
			enforcement = fence.Enforced
		}
		granted[s] = fence.SlatProfile{Mode: req[s], Enforcement: enforcement}
	}
	return granted, nil
}
func (f *fakeLauncher) PreflightSignIn(context.Context, *driver.Engagement) error {
	f.preflightCalls++
	return f.preflightErr
}
func (f *fakeLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	f.capturedBrief = brief
	f.capturedWorkdir = e.Workdir
	f.capturedFence = e.Fence
	if f.providerPidCB != nil {
		f.providerPidCB(424242)
	}
	if f.invokeEnv != nil {
		env := *f.invokeEnv
		env.EngagementID = e.EngagementID
		env.Turn = e.Turn
		if !f.skipArtifactWrite && env.Status == envelope.StatusSuccess && e.Workdir != nil && *e.Workdir != "" {
			content := f.artifactContent
			if len(content) == 0 {
				content = []byte("fake artifact")
			}
			path := filepath.Join(*e.Workdir, e.EngagementID+".result")
			if err := os.WriteFile(path, content, 0o644); err != nil {
				panic(fmt.Sprintf("fakeLauncher: write assigned artifact %s: %v", path, err))
			}
		}
		return &env, f.invokeErr
	}
	return nil, f.invokeErr
}
func (f *fakeLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	f.capturedResumeFence = e.Fence
	if f.resumeEnv == nil {
		return nil, f.resumeErr
	}
	env := *f.resumeEnv
	env.EngagementID = e.EngagementID
	env.Turn = e.Turn
	if !f.skipArtifactWrite && env.Status == envelope.StatusSuccess && e.Workdir != nil && *e.Workdir != "" {
		content := f.artifactContent
		if len(content) == 0 {
			content = []byte("fake artifact")
		}
		path := filepath.Join(*e.Workdir, e.EngagementID+".result")
		if err := os.WriteFile(path, content, 0o644); err != nil {
			return nil, fmt.Errorf("fakeLauncher: write assigned artifact %s: %w", path, err)
		}
	}
	return &env, f.resumeErr
}

func testOpts(t *testing.T, request string) AskOptions {
	t.Helper()
	root := t.TempDir()
	return AskOptions{
		Request:        request,
		Seat:           "codex",
		ModelRequested: "gpt-5.6-terra",
		RegistryRoot:   filepath.Join(root, "registry"),
		BlobRoot:       filepath.Join(root, "blobs"),
		EnvelopeRoot:   filepath.Join(root, "envelopes"),
		// ScratchRoot MUST be pinned under t.TempDir(): the package-level
		// default (ScratchRoot const, ".peerrobots/scratch") is relative to
		// the process cwd, which under `go test` is this package's source
		// directory — leaving it unset here would pollute
		// internal/peer/engage/.peerrobots/scratch/ with one directory per
		// test run.
		ScratchRoot: filepath.Join(root, "scratch"),
		LogDir:      filepath.Join(root, "events"),
		SessionID:   "test-session",
		RunID:       "test-run",
	}
}

func readEvents(t *testing.T, logDir string) []map[string]interface{} {
	t.Helper()
	f, err := os.Open(filepath.Join(logDir, "events.jsonl"))
	if err != nil {
		t.Fatalf("open events.jsonl: %v", err)
	}
	defer f.Close()
	var out []map[string]interface{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), pevent.ReaderMaxLineBytes)
	for scanner.Scan() {
		var m map[string]interface{}
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal event line: %v", err)
		}
		out = append(out, m)
	}
	return out
}

func TestAsk_HappyPath(t *testing.T) {
	opts := testOpts(t, "what is 2+2?")
	observed := "gpt-5.6-terra"
	source := "test"
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "thread", ID: strPtr("th_1"), Scope: envelope.ScopeAnySession},
			Model:           envelope.Model{Requested: "gpt-5.6-terra", Observed: &observed, Verification: envelope.Observed, Source: &source},
			Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(10), Output: int64Ptr(4)},
			Response:        &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
			StartedAt:       "2026-08-06T00:00:00Z",
			EndedAt:         "2026-08-06T00:00:01Z",
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if result.Refused || result.Failed {
		t.Fatalf("expected success, got refused=%v failed=%v", result.Refused, result.Failed)
	}
	if result.EngagementID == "" {
		t.Fatal("expected a minted engagement id")
	}

	rows, _ := engagementRows(opts.RegistryRoot)
	if len(rows) != 1 {
		t.Fatalf("expected one registry row, got %d", len(rows))
	}

	envPath := filepath.Join(opts.EnvelopeRoot, result.EngagementID, "1.json")
	if _, err := os.Stat(envPath); err != nil {
		t.Fatalf("expected envelope at %s: %v", envPath, err)
	}

	events := readEvents(t, opts.LogDir)
	if len(events) != 3 {
		t.Fatalf("expected engagement_started + lease_renewed + engagement_captured, got %d events", len(events))
	}
	if events[0]["event_type"] != "engagement_started" {
		t.Fatalf("expected first event engagement_started, got %v", events[0]["event_type"])
	}
	if events[1]["event_type"] != "lease_renewed" {
		t.Fatalf("expected second event lease_renewed, got %v", events[1]["event_type"])
	}
	if events[2]["event_type"] != "engagement_captured" {
		t.Fatalf("expected third event engagement_captured, got %v", events[2]["event_type"])
	}
	for _, ev := range events {
		if ev["engagement_id"] != result.EngagementID {
			t.Fatalf("event engagement_id mismatch: %v", ev["engagement_id"])
		}
	}
}

func postRunHashDowngrade(request fence.Request) fence.Profile {
	downgraded := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		downgraded[slat] = fence.SlatProfile{
			Mode:        request[slat],
			Enforcement: fence.Honor,
			HonorReason: fence.ReasonUnmeasured,
			Detail:      fence.Detail("frozen agy SHA-256 changed after the provider started"),
		}
	}
	return downgraded
}

func postRunHashDowngradeRecord(request fence.Request) *envelope.FenceDowngrade {
	slats := make([]envelope.FenceSlatDowngrade, 0, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		slats = append(slats, envelope.FenceSlatDowngrade{
			Slat:      slat,
			Preflight: fence.Enforced,
			Invoke:    fence.Honor,
		})
	}
	return &envelope.FenceDowngrade{
		Reason: envelope.FenceDowngradeReasonBinaryIdentityChanged,
		Slats:  slats,
	}
}

func TestAsk_PreservesDriverFenceDowngradeInStoredResult(t *testing.T) {
	opts := testOpts(t, "review this")
	opts.Seat = "gemini"
	observed, source := "gemini-3.6-flash-low", "fixture"
	launcher := &fakeLauncher{
		seat: "gemini",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "gemini",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "conversation", ID: strPtr("conv-1"), Scope: envelope.ScopeAnySession},
			Model:           envelope.Model{Requested: observed, Observed: &observed, Verification: envelope.Observed, Source: &source},
			Usage:           envelope.UnreportedUsage(),
			Response:        &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
			Fence:           postRunHashDowngrade(DefaultAskRequest()),
			FenceBasis:      fence.BasisApplied,
			FenceDowngrade:  postRunHashDowngradeRecord(DefaultAskRequest()),
			StartedAt:       "2026-12-14T00:00:00Z",
			EndedAt:         "2026-12-14T00:00:01Z",
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if !fence.IsComplete(launcher.capturedFence) || launcher.capturedFence[fence.SlatFS].Enforcement != fence.Enforced {
		t.Fatalf("fixture did not enter Ask with an enforced preflight grant: %+v", launcher.capturedFence)
	}
	for _, slat := range fence.AllSlats {
		if got := result.Envelope.Fence[slat]; got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnmeasured {
			t.Errorf("AskResult fence[%s] = %+v, want the driver's honor/unmeasured downgrade", slat, got)
		}
	}
	stored, err := readStoredEnvelope(opts.EnvelopeRoot, result.EngagementID, 1)
	if err != nil {
		t.Fatalf("read stored result JSON: %v", err)
	}
	if stored.FenceBasis != fence.BasisApplied {
		t.Fatalf("stored fence_basis = %q, want %q", stored.FenceBasis, fence.BasisApplied)
	}
	for _, slat := range fence.AllSlats {
		if got := stored.Fence[slat]; got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnmeasured {
			t.Errorf("stored JSON fence[%s] = %+v, want the driver's honor/unmeasured downgrade", slat, got)
		}
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load stored row: %v", err)
	}
	if row.Fence[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("stored row fs enforcement = %q, want reported honor", row.Fence[fence.SlatFS].Enforcement)
	}
	if row.PostRunFenceDowngrade == nil || row.PostRunFenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged {
		t.Fatalf("stored row lost binary-identity taint: %+v", row.PostRunFenceDowngrade)
	}
}

func TestAsk_SignInPreflightRefusesBeforeProviderAndPersistsTurnZeroWire(t *testing.T) {
	opts := testOpts(t, "must not reach provider")
	launcher := &fakeLauncher{seat: "codex", preflightErr: errors.New("fixture signed out"), invokeEnv: successEnvelope(t)}
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if !result.Refused || result.Envelope == nil || result.Envelope.Turn != 0 || result.Envelope.Status != envelope.StatusRefused || result.Envelope.Error == nil || result.Envelope.Error.Code != "sign_in_required" {
		t.Fatalf("preflight result = %+v", result)
	}
	if launcher.preflightCalls != 1 || launcher.capturedBrief != "" {
		t.Fatalf("provider ran after sign-in refusal: preflight=%d brief=%q", launcher.preflightCalls, launcher.capturedBrief)
	}
	raw, err := os.ReadFile(filepath.Join(opts.EnvelopeRoot, result.EngagementID, "0.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"status": "refused"`) || !strings.Contains(string(raw), `"code": "sign_in_required"`) || strings.Contains(string(raw), "must not reach provider") {
		t.Fatalf("turn-zero wire = %s", raw)
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil || row.State != registry.StateError || row.Turns != 0 {
		t.Fatalf("registry after preflight = row=%+v err=%v", row, err)
	}
}

func TestSignInRefusalCodeSeparatesMissingAndSlowFromSignedOut(t *testing.T) {
	for code, want := range map[string]string{driver.SignInSeatMissing: "seat_unavailable", driver.SignInTimedOut: "sign_in_check_timed_out", driver.SignInNotSignedIn: "sign_in_required"} {
		if got := signInRefusalCode(&driver.SignInError{Code: code}); got != want {
			t.Errorf("%s = %s, want %s", code, got, want)
		}
	}
}

func TestAsk_EventsFileNeverCarriesTheSeatsAnswerText(t *testing.T) {
	opts := testOpts(t, "what is 2+2?")
	observed := "gpt-5.6-terra"
	source := "test"
	const marker = "UNIQUE_SEAT_ANSWER_MARKER_jpq2m9"
	responseDir := t.TempDir()
	responsePath := filepath.Join(responseDir, "response.raw")
	responseText := "The answer is 4. " + marker
	if err := os.WriteFile(responsePath, []byte(responseText), 0o644); err != nil {
		t.Fatalf("write fake seat response: %v", err)
	}
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "thread", ID: strPtr("th_marker"), Scope: envelope.ScopeAnySession},
			Model:           envelope.Model{Requested: "gpt-5.6-terra", Observed: &observed, Verification: envelope.Observed, Source: &source},
			Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(10), Output: int64Ptr(4)},
			Response:        &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: responsePath, Bytes: int64(len(responseText))},
			StartedAt:       "2026-08-06T00:00:00Z",
			EndedAt:         "2026-08-06T00:00:01Z",
		},
	}

	if _, err := Ask(context.Background(), opts, launcher); err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(opts.LogDir, "events.jsonl"))
	if err != nil {
		t.Fatalf("read events.jsonl: %v", err)
	}
	if !strings.Contains(responseText, marker) {
		t.Fatal("test bug: marker not even in the fixture response text")
	}
	if strings.Contains(string(raw), marker) {
		t.Fatalf("the seat's answer text leaked into the control-plane events file:\n%s", raw)
	}
}

func TestAsk_EveryEventCarriesDelegationID(t *testing.T) {
	opts := testOpts(t, "what is 2+2?")
	observed := "gpt-5.6-terra"
	source := "test"
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "thread", ID: strPtr("th_1"), Scope: envelope.ScopeAnySession},
			Model:           envelope.Model{Requested: "gpt-5.6-terra", Observed: &observed, Verification: envelope.Observed, Source: &source},
			Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(10), Output: int64Ptr(4)},
			Response:        &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
			StartedAt:       "2026-08-06T00:00:00Z",
			EndedAt:         "2026-08-06T00:00:01Z",
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if result.DelegationID == "" {
		t.Fatal("expected a minted delegation id")
	}

	events := readEvents(t, opts.LogDir)
	if len(events) == 0 {
		t.Fatal("vacuity guard: no events written")
	}
	for i, ev := range events {
		if ev["delegation_id"] != result.DelegationID {
			t.Fatalf("event %d (%v) delegation_id = %v, want %q", i, ev["event_type"], ev["delegation_id"], result.DelegationID)
		}
	}
}

func TestAsk_FenceRefusal_NoProviderCall(t *testing.T) {
	opts := testOpts(t, "do something the fence forbids")
	invoked := false
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  fence.Violation{Slat: fence.SlatLedger, Requested: "write", CeilingMode: "none"},
		fenceCeil: fence.Profile{},
	}
	launcher.invokeErr = nil
	_ = invoked

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if !result.Refused {
		t.Fatal("expected a fence refusal")
	}
	if result.Envelope.Turn != 0 {
		t.Fatalf("expected turn 0 on refusal, got %d", result.Envelope.Turn)
	}
	if result.Envelope.Status != envelope.StatusRefused {
		t.Fatalf("expected status refused, got %s", result.Envelope.Status)
	}
	if result.Envelope.Error == nil || result.Envelope.Error.Code != "fence_violation" {
		t.Fatalf("expected error.code fence_violation, got %+v", result.Envelope.Error)
	}

	events := readEvents(t, opts.LogDir)
	if len(events) != 1 {
		t.Fatalf("expected exactly one event (engagement_failed, no engagement_started), got %d", len(events))
	}
	if events[0]["event_type"] != "engagement_failed" {
		t.Fatalf("expected engagement_failed, got %v", events[0]["event_type"])
	}
}

type missingCLILauncher struct{ *fakeLauncher }

func (missingCLILauncher) CheckInstalled() error {
	return driver.SeatMissingError("copilot", "copilot")
}

func TestMissingCLIIsRefusedBeforeItsWriteLimit(t *testing.T) {
	askLauncher := missingCLILauncher{&fakeLauncher{seat: "copilot", fenceCeil: fence.DegenerateProfile()}}
	res, err := Ask(context.Background(), testOpts(t, "question"), askLauncher)
	if err != nil {
		t.Fatal(err)
	}
	if res.Envelope == nil || res.Envelope.Error == nil || res.Envelope.Error.Code != "seat_unavailable" || askLauncher.capturedBrief != "" {
		t.Errorf("ask = %+v, want seat_unavailable and no provider call", res.Envelope)
	}
	hireLauncher := missingCLILauncher{&fakeLauncher{seat: "copilot", fenceCeil: fence.DegenerateProfile()}}
	hired, err := Hire(context.Background(), testHireOpts(t, gitTestRepo(t)), hireLauncher)
	if err != nil {
		t.Fatal(err)
	}
	v := hired.Voices[0]
	if v.Envelope == nil || v.Envelope.Error == nil || v.Envelope.Error.Code != "seat_unavailable" || hireLauncher.capturedBrief != "" {
		t.Errorf("hire = %+v, want seat_unavailable and no provider call", v.Envelope)
	}
	var notStarted *NudgeNotStartedError
	if _, err := nudgeFence(askLauncher, &registry.Row{EngagementID: "eng_x", Seat: "copilot", Verb: "ask"}); !errors.As(err, &notStarted) || notStarted.Code != "seat_unavailable" {
		t.Errorf("follow-up = %v, want seat_unavailable", err)
	}
}

func TestAsk_HappyPath_FenceBasisApplied(t *testing.T) {
	opts := testOpts(t, "what is 2+2?")
	observed := "gpt-5.6-terra"
	source := "test"
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.Continuation{Kind: "thread", ID: strPtr("th_2"), Scope: envelope.ScopeAnySession},
			Model:           envelope.Model{Requested: "gpt-5.6-terra", Observed: &observed, Verification: envelope.Observed, Source: &source},
			Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(10), Output: int64Ptr(4)},
			Response:        &envelope.Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: writeTempResponse(t), Bytes: 4},
			StartedAt:       "2026-08-06T00:00:00Z",
			EndedAt:         "2026-08-06T00:00:01Z",
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if result.Envelope.FenceBasis != fence.BasisApplied {
		t.Fatalf("expected fence_basis %q on a real turn, got %q", fence.BasisApplied, result.Envelope.FenceBasis)
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load registry row: %v", err)
	}
	if row.FenceBasis != fence.BasisApplied {
		t.Fatalf("expected row fence_basis %q, got %q", fence.BasisApplied, row.FenceBasis)
	}
}

func TestAsk_FenceRefusal_ErrorCodeSplit(t *testing.T) {
	t.Run("real violation keeps fence_violation", func(t *testing.T) {
		opts := testOpts(t, "do something the fence forbids")
		launcher := &fakeLauncher{
			seat:      "codex",
			fenceErr:  fence.Violation{Slat: fence.SlatLedger, Requested: "write", CeilingMode: "none"},
			fenceCeil: fence.Profile{},
		}
		result, err := Ask(context.Background(), opts, launcher)
		if err != nil {
			t.Fatalf("Ask returned error: %v", err)
		}
		if result.Envelope.Error == nil || result.Envelope.Error.Code != "fence_violation" {
			t.Fatalf("expected error.code fence_violation, got %+v", result.Envelope.Error)
		}
		if result.Envelope.FenceBasis != fence.BasisRefusedCeiling {
			t.Fatalf("expected fence_basis %q, got %q", fence.BasisRefusedCeiling, result.Envelope.FenceBasis)
		}
	})

	t.Run("non-violation fence error gets fence_config_error", func(t *testing.T) {
		opts := testOpts(t, "trigger a malformed fence request")
		launcher := &fakeLauncher{
			seat:      "codex",
			fenceErr:  fmt.Errorf("fence: request missing required limit %q", fence.SlatSecrets),
			fenceCeil: nil,
		}
		result, err := Ask(context.Background(), opts, launcher)
		if err != nil {
			t.Fatalf("Ask returned error: %v", err)
		}
		if result.Envelope.Error == nil || result.Envelope.Error.Code != "fence_config_error" {
			t.Fatalf("expected error.code fence_config_error, got %+v", result.Envelope.Error)
		}
		if result.Envelope.FenceBasis != fence.BasisRefusedCeiling {
			t.Fatalf("expected fence_basis %q, got %q", fence.BasisRefusedCeiling, result.Envelope.FenceBasis)
		}
		if len(result.Envelope.Fence) != len(fence.AllSlats) {
			t.Fatalf("expected a full degenerate profile on nil ceiling, got %d slats", len(result.Envelope.Fence))
		}
	})

	t.Run("all four Violation forms (value, pointer, each wrapped) resolve to fence_violation", func(t *testing.T) {
		baseViolation := fence.Violation{Slat: fence.SlatLedger, Requested: "write", CeilingMode: "none"}

		cases := []struct {
			name string
			err  error
		}{
			{"bare value", baseViolation},
			{"bare pointer", &baseViolation},
			{"wrapped value", fmt.Errorf("fence: preflight failed: %w", baseViolation)},
			{"wrapped pointer", fmt.Errorf("fence: preflight failed: %w", &baseViolation)},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				opts := testOpts(t, "do something the fence forbids: "+tc.name)
				launcher := &fakeLauncher{
					seat:      "codex",
					fenceErr:  tc.err,
					fenceCeil: fence.Profile{},
				}
				result, err := Ask(context.Background(), opts, launcher)
				if err != nil {
					t.Fatalf("Ask returned error: %v", err)
				}
				if result.Envelope.Error == nil || result.Envelope.Error.Code != "fence_violation" {
					t.Fatalf("expected error.code fence_violation, got %+v", result.Envelope.Error)
				}
				if result.Envelope.FenceBasis != fence.BasisRefusedCeiling {
					t.Fatalf("expected fence_basis %q, got %q", fence.BasisRefusedCeiling, result.Envelope.FenceBasis)
				}
			})
		}
	})
}

func TestAsk_ParentAdmissionRefusalsSurfaceCodesAndPersist(t *testing.T) {
	cases := []struct {
		name string
		code string
		seed func(t *testing.T, opts AskOptions, parentID string)
	}{
		{
			name: "missing",
			code: "parent_missing",
			seed: func(t *testing.T, opts AskOptions, parentID string) {},
		},
		{
			name: "unreadable",
			code: "parent_unreadable",
			seed: func(t *testing.T, opts AskOptions, parentID string) {
				t.Helper()
				if err := os.MkdirAll(opts.RegistryRoot, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(opts.RegistryRoot, parentID+".json"), []byte("{not json"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "not spawnable",
			code: "parent_not_spawnable",
			seed: func(t *testing.T, opts AskOptions, parentID string) {
				t.Helper()
				parentOpts := opts
				parentOpts.engagementID = parentID
				parentOpts.BudgetGetenv = func(key string) string {
					if key == "PEER_ASK_LIMIT" {
						return "2"
					}
					return ""
				}
				if _, err := MintAskContext(context.Background(), parentOpts, &fakeLauncher{seat: "codex"}); err != nil {
					t.Fatalf("mint non-spawnable parent: %v", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := testOpts(t, "child admission should be refused")
			idSuffix := strings.ReplaceAll(tc.name, " ", "_")
			parentID := "eng_parent_" + idSuffix
			tc.seed(t, opts, parentID)
			childID := "eng_ask_child_" + idSuffix
			opts.engagementID = childID
			opts.askPlanRole = "ask_0"
			opts.askPlanGrant = &admissionrecord.PlanGrant{
				RequestSHA256: strings.Repeat("a", 64),
				GrantVersion:  2,
				PlanID:        parentID,
				Kind:          admissionrecord.KindAskPlan,
				AdmittedAt:    "2026-11-06T00:00:00Z",
				Mode:          "enforced",
				Limit:         1,
				WindowSeconds: 60,
				CountBefore:   0,
				CountAfter:    1,
				CountUnit:     admissionrecord.CountUnit,
				PoolScope:     admissionrecord.PoolScope,
				ChargedUnits:  1,
				Slots:         []admissionrecord.Slot{{ID: childID, Role: "ask_0"}},
			}
			sha := strings.Repeat("e", 64)
			launcher := &identityLauncher{
				fakeLauncher: &fakeLauncher{seat: "codex"},
				identity:     driver.SeatIdentity{SHA256: &sha, AuthSource: "codex_home_login", Tier: driver.TierProcess},
			}
			result, err := Ask(context.Background(), opts, launcher)
			if err != nil {
				t.Fatalf("Ask returned error: %v", err)
			}
			if !result.Refused || result.Envelope == nil || result.Envelope.Error == nil || result.Envelope.Error.Code != tc.code {
				t.Fatalf("result = %+v, want refused envelope error.code=%q", result, tc.code)
			}
			if result.Envelope.SeatSHA256 == nil || *result.Envelope.SeatSHA256 != sha || result.Envelope.AuthSource != "codex_home_login" {
				t.Fatalf("parent-refusal seat identity = %#v", result.Envelope)
			}
			row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
			if err != nil {
				t.Fatalf("load persisted refusal row: %v", err)
			}
			if row.State != registry.StateError || row.ParentEngagementID == nil || *row.ParentEngagementID != parentID {
				t.Fatalf("persisted refusal row = %+v, want state=error retaining parent %q", row, parentID)
			}
			if row.AskPlanGrant == nil || row.AskPlanRole != "ask_0" {
				t.Fatalf("persisted refusal dropped ask-plan custody: %+v", row)
			}
			data, err := os.ReadFile(filepath.Join(opts.EnvelopeRoot, result.EngagementID, "0.json"))
			if err != nil {
				t.Fatalf("read refusal envelope: %v", err)
			}
			var stored envelope.Envelope
			if err := json.Unmarshal(data, &stored); err != nil {
				t.Fatalf("decode refusal envelope: %v", err)
			}
			if stored.Error == nil || stored.Error.Code != tc.code {
				t.Fatalf("stored envelope error = %+v, want code=%q", stored.Error, tc.code)
			}
		})
	}
}

func TestAsk_FenceRefusal_PartialCeilingProfileSubstitutesDegenerate(t *testing.T) {
	opts := testOpts(t, "trigger a violation against an incomplete ceiling")
	partial := fence.Profile{
		fence.SlatFS: {Mode: "readonly", Enforcement: fence.Enforced},
	}
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  fence.Violation{Slat: fence.SlatFS, Requested: "live", CeilingMode: "readonly"},
		fenceCeil: partial,
	}
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if len(result.Envelope.Fence) != len(fence.AllSlats) {
		t.Fatalf("expected the partial profile to be replaced by a full degenerate profile, got %d slats", len(result.Envelope.Fence))
	}
	for _, slat := range fence.AllSlats {
		if result.Envelope.Fence[slat].Mode != fence.ModeUnknown {
			t.Fatalf("slat %q: expected degenerate mode %q after partial-profile substitution, got %q", slat, fence.ModeUnknown, result.Envelope.Fence[slat].Mode)
		}
	}
	if result.Envelope.Error == nil || result.Envelope.Error.Code != "fence_violation" {
		t.Fatalf("expected error.code fence_violation, got %+v", result.Envelope.Error)
	}
}

func TestAsk_FailingEventWriter_NoRegistryRow(t *testing.T) {
	opts := testOpts(t, "trigger a failing event writer")
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	opts.LogDir = filepath.Join(blocker, "events")

	launcher := &fakeLauncher{seat: "codex"}
	if _, err := Ask(context.Background(), opts, launcher); err == nil {
		t.Fatal("expected Ask to return an error when the event writer cannot be opened")
	}

	entries, _ := engagementRows(opts.RegistryRoot)
	if len(entries) != 0 {
		t.Fatalf("expected no registry row when the event writer fails before Create, found %d", len(entries))
	}
}

func TestAsk_FenceFailure_RowCreatedAlreadyValid(t *testing.T) {
	opts := testOpts(t, "trigger a fence failure")
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  fence.Violation{Slat: fence.SlatLedger, Requested: "write", CeilingMode: "none"},
		fenceCeil: fence.Profile{},
	}
	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if !result.Refused {
		t.Fatal("expected a fence refusal")
	}

	entries, _ := engagementRows(opts.RegistryRoot)
	if len(entries) != 1 {
		t.Fatalf("expected exactly one registry row, got %d", len(entries))
	}

	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load registry row: %v", err)
	}
	if row.Fence == nil {
		t.Fatal("expected row.Fence to be populated at Create time, never left nil")
	}
	if row.FenceBasis != fence.BasisRefusedCeiling {
		t.Fatalf("expected row.FenceBasis %q, got %q", fence.BasisRefusedCeiling, row.FenceBasis)
	}
}

func TestAsk_ProviderFailure(t *testing.T) {
	opts := testOpts(t, "trigger a provider failure")
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusError,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
			Usage:           envelope.CaptureFailedUsage(),
			Error:           &envelope.Error{Code: "seat_unavailable", Message: "codex exec produced no turn.started event at all"},
			StartedAt:       "2026-08-06T00:00:00Z",
			EndedAt:         "2026-08-06T00:00:01Z",
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if !result.Failed {
		t.Fatal("expected a provider failure result")
	}

	events := readEvents(t, opts.LogDir)
	if len(events) != 3 {
		t.Fatalf("expected engagement_started + lease_renewed + engagement_failed, got %d", len(events))
	}
	if events[1]["event_type"] != "lease_renewed" || events[2]["event_type"] != "engagement_failed" {
		t.Fatalf("expected lease_renewed then engagement_failed, got %v then %v", events[1]["event_type"], events[2]["event_type"])
	}
}

func TestAsk_ProviderRefusal_SetsAskResultRefused(t *testing.T) {
	opts := testOpts(t, "trigger a provider refusal")
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			DriverTier:      "process",
			Status:          envelope.StatusRefused,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gpt-5.6-terra"),
			Usage:           envelope.CaptureFailedUsage(),
			Error:           &envelope.Error{Code: refusal.CodeProviderRefused, Message: "claude declined the request in-band (api_refusal_category=bio)"},
			StartedAt:       "2026-09-02T00:00:00Z",
			EndedAt:         "2026-09-02T00:00:01Z",
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask returned error: %v", err)
	}
	if !result.Refused {
		t.Fatal("expected AskResult.Refused=true for a driver-emitted StatusRefused envelope")
	}
	if !result.Failed {
		t.Fatal("expected AskResult.Failed=true too — Refused adds specificity, it does not replace the existing non-success signal")
	}
	if result.Envelope.Error.Code != refusal.CodeProviderRefused {
		t.Fatalf("Envelope.Error.Code = %q, want %q (the MCP tool and CLI stderr both read this field verbatim)", result.Envelope.Error.Code, refusal.CodeProviderRefused)
	}
}

func strPtr(s string) *string { return &s }
func int64Ptr(i int64) *int64 { return &i }

func writeTempResponse(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "response.raw")
	if err := os.WriteFile(path, []byte("four"), 0o644); err != nil {
		t.Fatalf("write temp response: %v", err)
	}
	return path
}

func engagementRows(root string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(root)
	var rows []os.DirEntry
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "eng_") && strings.HasSuffix(entry.Name(), ".json") && !strings.HasSuffix(entry.Name(), ".lease.json") {
			rows = append(rows, entry)
		}
	}
	return rows, err
}
