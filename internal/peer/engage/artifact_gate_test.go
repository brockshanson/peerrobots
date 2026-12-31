// artifact_gate_test.go proves the per-seat rollout gate against real
// drivers, not the always-writes fake launcher scratch_artifact_test.go
// otherwise uses — that fake never models a seat whose fence is merely
// Honor, so it cannot exercise the case where the assigned-artifact
// contract must not apply. These tests use the real codex.Driver and the
// real claude.Driver, each wired the same way askseat.ResolveLauncher
// wires them for `ask` (codex: WorkspaceWrite:true, fs Enforced and
// write-capable; claude: fs Enforced too, but NoFSWriteTool()==true makes
// it write-incapable — the gate's second axis is what distinguishes these
// two, not the Enforcement word alone), with only the Runner (subprocess)
// faked.
package engage

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	claudedriver "github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

type fakeCodexRunner struct{ seatPath string }

func (f *fakeCodexRunner) SeatExecutable(string) string { return f.seatPath }

func (f *fakeCodexRunner) Run(_ context.Context, _ string, _ []string, _ string, _ []string, _ *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	if pidCB != nil {
		pidCB(424242)
	}
	stream := []byte(`{"type":"thread.started","thread_id":"t1"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"ok, done (but I did not write the file)"}}
{"type":"turn.completed","usage":{}}
`)
	if tap != nil {
		return provstream.CopyAndTap(bytes.NewReader(stream), tap)
	}
	return stream, nil
}

func TestAsk_Codex_RealDriver_MissingArtifact_StillEnforced(t *testing.T) {
	opts := testOpts(t, "answer inline, do not write the file")
	opts.BudgetGetenv = statedPolicyEnv(t, "secrets: anything\n")
	rec := &argvRecorder{}
	launcher := codexdriver.New(codexdriver.Config{
		Runner:         &recordingCodexRunner{fakeCodexRunner: fakeCodexRunner{seatPath: fakecli.Install(t, t.TempDir(), "codex", fakecli.Config{})}, rec: rec},
		WorkspaceWrite: true,
		BlobRoot:       opts.BlobRoot,
		VersionProbe:   func() string { return "codex-cli " + codexdriver.CodexVersionMeasured() },
		SignInProbe:    signedInPreflight,
	})

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if runtime.GOOS == "windows" {
		if !result.Refused || result.Failed || result.Envelope.Error == nil || result.Envelope.Error.Code != "fence_unenforced" || len(rec.args) != 0 {
			t.Fatalf("Windows without a configured mxc fence must refuse before provider invocation, got refused=%v failed=%v args=%q env=%+v", result.Refused, result.Failed, rec.args, result.Envelope)
		}
		return
	}
	if !result.Failed {
		t.Fatalf("expected the real codex driver's real Fence() to report fs Enforced, and the missing artifact to fail the turn loudly; got refused=%v failed=%v env=%+v",
			result.Refused, result.Failed, result.Envelope)
	}
	if result.Envelope.Error == nil || result.Envelope.Error.Code != harvestOutputMissingCode {
		t.Fatalf("expected error.code %q, got %+v", harvestOutputMissingCode, result.Envelope.Error)
	}
	if result.Envelope.Fence == nil || result.Envelope.Fence["fs"].Enforcement != "enforced" {
		t.Fatalf("expected the real codex ceiling to report fs enforced (precondition for this test to mean anything), got %+v", result.Envelope.Fence)
	}
}

const okClaudeStdoutFmt = `[
  {"type":"system","subtype":"init","session_id":%q,"model":%q},
  {"type":"assistant","session_id":%q,"message":{"model":%q,"content":[{"type":"text","text":"ok"}]}},
  {"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":%q}
]`

type fakeClaudeRunner struct{ seatPath string }

func (f *fakeClaudeRunner) SeatExecutable(string) string { return f.seatPath }

func (f *fakeClaudeRunner) Run(_ context.Context, _ string, _ []string, _ string, _ []string, _ *bytes.Buffer, pidCB func(pid int)) ([]byte, error) {
	if pidCB != nil {
		pidCB(424243)
	}
	return []byte(fmt.Sprintf(okClaudeStdoutFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1")), nil
}

func buildNativeArtifactGateSeat(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join(root, "native-seat.go")
	if err := os.WriteFile(source, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "claude")
	build := exec.Command("go", "build", "-o", binary, source)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build native Claude fixture: %v\n%s", err, out)
	}
	return binary
}

func TestAsk_Claude_RealDriver_PlainAskSucceeds(t *testing.T) {
	opts := testOpts(t, "reply with the single word ok")
	opts.Seat = "claude"
	launcher := claudedriver.New(claudedriver.Config{
		Runner:      &fakeClaudeRunner{seatPath: buildNativeArtifactGateSeat(t)},
		BlobRoot:    opts.BlobRoot,
		SignInProbe: signedInPreflight,
	})

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Refused || result.Failed {
		t.Fatalf("expected the D7 gate to withhold the assigned-artifact contract on claude (fs Enforced but write-incapable) and let the pre-existing message-trust path succeed; got refused=%v failed=%v env=%+v",
			result.Refused, result.Failed, result.Envelope)
	}
	if result.Envelope.Fence == nil || result.Envelope.Fence["fs"].Enforcement != "enforced" {
		t.Fatalf("expected the real claude ceiling to report fs enforced (precondition for this test to mean anything, sample0056), got %+v", result.Envelope.Fence)
	}
	if result.Envelope.Response == nil {
		t.Fatal("expected a Response (the message-channel text, since the artifact contract did not apply)")
	}

	events := readEvents(t, opts.LogDir)
	var captured map[string]interface{}
	for _, e := range events {
		if e["event_type"] == "engagement_captured" {
			captured = e
		}
	}
	if captured == nil {
		t.Fatal("expected an engagement_captured event")
	}
	data, _ := captured["data"].(map[string]interface{})
	if data == nil || data["artifact_contract"] != "not_applied" {
		t.Fatalf("expected engagement_captured.data.artifact_contract == %q (D7's own disclosure requirement), got %v", "not_applied", data)
	}
	if _, has := data["message_blob_sha256"]; has {
		t.Fatalf("message_blob_sha256 should be absent — the contract never applied, so there is no artifact blob to distinguish the message from, got %v", data)
	}
}

type noWriteLauncher struct {
	*fakeLauncher
}

func (noWriteLauncher) NoFSWriteTool() bool { return true }

type writeCapableViaInterfaceLauncher struct {
	*fakeLauncher
}

func (writeCapableViaInterfaceLauncher) NoFSWriteTool() bool { return false }

func TestArtifactContractApplies_SecondAxis(t *testing.T) {
	enforcedFS := fence.Profile{fence.SlatFS: fence.SlatProfile{Mode: "worktree", Enforcement: fence.Enforced}}
	honorFS := fence.Profile{fence.SlatFS: fence.SlatProfile{Mode: "worktree", Enforcement: fence.Honor, HonorReason: fence.ReasonUnset}}

	cases := []struct {
		name        string
		granted     fence.Profile
		writeCap    bool
		wantApplies bool
	}{
		{"enforced+write-capable applies (codex/gemini shape)", enforcedFS, true, true},
		{"enforced+write-INcapable withheld (claude shape, sample0056)", enforcedFS, false, false},
		{"honor+write-capable withheld (pre-sample0056 shape)", honorFS, true, false},
		{"honor+write-incapable withheld", honorFS, false, false},
		{"nil profile always withheld", nil, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := artifactContractApplies(tc.granted, tc.writeCap); got != tc.wantApplies {
				t.Errorf("artifactContractApplies(%+v, %v) = %v, want %v", tc.granted, tc.writeCap, got, tc.wantApplies)
			}
		})
	}

	plain := &fakeLauncher{}
	if !seatWriteCapable(plain) {
		t.Error("seatWriteCapable(plain launcher) = false, want true (default write-capable when fsWriteIncapable is not implemented)")
	}
	noWrite := noWriteLauncher{fakeLauncher: &fakeLauncher{}}
	if seatWriteCapable(noWrite) {
		t.Error("seatWriteCapable(NoFSWriteTool()==true launcher) = true, want false")
	}
	implementsButCapable := writeCapableViaInterfaceLauncher{fakeLauncher: &fakeLauncher{}}
	if !seatWriteCapable(implementsButCapable) {
		t.Error("seatWriteCapable(NoFSWriteTool()==false launcher) = false, want true — implementing the interface alone must not flip this")
	}
}

type argvRecorder struct{ args []string }

func (r *argvRecorder) joined() string { return strings.Join(r.args, "\n") }

type recordingClaudeRunner struct {
	fakeClaudeRunner
	rec *argvRecorder
}

func (f *recordingClaudeRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, pidCB func(pid int)) ([]byte, error) {
	f.rec.args = append([]string(nil), args...)
	return f.fakeClaudeRunner.Run(ctx, name, args, dir, env, stderrW, pidCB)
}

type recordingCodexRunner struct {
	fakeCodexRunner
	rec *argvRecorder
}

func (f *recordingCodexRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderrW *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	f.rec.args = append([]string(nil), args...)
	return f.fakeCodexRunner.Run(ctx, name, args, dir, env, stderrW, tap, pidCB)
}

func TestAsk_Codex_RealDriver_NoModifyFilesRequest_ExplainsArtifactException(t *testing.T) {
	const request = "Reply with exactly GUI_PATH_OK. Do not run tools or modify files."
	opts := testOpts(t, request)
	opts.BudgetGetenv = statedPolicyEnv(t, "secrets: anything\n")
	rec := &argvRecorder{}
	launcher := codexdriver.New(codexdriver.Config{
		Runner:         &recordingCodexRunner{fakeCodexRunner: fakeCodexRunner{seatPath: fakecli.Install(t, t.TempDir(), "codex", fakecli.Config{})}, rec: rec},
		WorkspaceWrite: true,
		BlobRoot:       opts.BlobRoot,
		VersionProbe:   func() string { return "codex-cli " + codexdriver.CodexVersionMeasured() },
		SignInProbe:    signedInPreflight,
	})

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if runtime.GOOS == "windows" {
		if !result.Refused || result.Failed || result.Envelope.Error == nil || result.Envelope.Error.Code != "fence_unenforced" || len(rec.args) != 0 {
			t.Fatalf("Windows without a configured mxc fence must refuse before provider invocation, got refused=%v failed=%v args=%q env=%+v", result.Refused, result.Failed, rec.args, result.Envelope)
		}
		return
	}
	if !result.Failed || result.Envelope.Error == nil {
		t.Fatalf("a seat that answers inline but omits its required artifact must fail loudly, got failed=%v env=%+v", result.Failed, result.Envelope)
	}
	if got := rec.joined(); !strings.Contains(got, request) {
		t.Fatalf("recorded codex brief lost the user request: %q", got)
	}
	communicated := strings.Join(strings.Fields(rec.joined()+"\n"+result.Envelope.Error.Message), " ")
	for _, want := range []string{
		"Writing your answer to this one assigned path is Peer's own delivery channel.",
		"It is required and permitted even when the request asks you not to modify files or run tools.",
		"Instructions not to modify files apply to the user's workspace, not to this assigned path.",
		"the agent answered in chat but did not write its answer file",
		"Allow that one file in the request and ask again",
	} {
		if !strings.Contains(communicated, want) {
			t.Errorf("the exact no-modify-files path did not communicate %q; brief=%q error=%q", want, rec.joined(), result.Envelope.Error.Message)
		}
	}
	if result.Envelope.Response != nil {
		t.Fatalf("inline response must remain corroboration only, got %+v", result.Envelope.Response)
	}
}

func TestAsk_Claude_RealDriver_BriefOmitsWriteInstruction(t *testing.T) {
	const marker = "ASSIGNED OUTPUT PATH"
	const request = "Reply with the single word: pong"

	claudeRec := &argvRecorder{}
	copts := testOpts(t, request)
	copts.Seat = "claude"
	claudeLauncher := claudedriver.New(claudedriver.Config{
		Runner: &recordingClaudeRunner{
			fakeClaudeRunner: fakeClaudeRunner{seatPath: buildNativeArtifactGateSeat(t)},
			rec:              claudeRec,
		},
		BlobRoot:    copts.BlobRoot,
		SignInProbe: signedInPreflight,
	})
	if _, err := Ask(context.Background(), copts, claudeLauncher); err != nil {
		t.Fatalf("claude Ask: %v", err)
	}
	if !strings.Contains(claudeRec.joined(), request) {
		t.Fatalf("claude argv does not carry the request at all (recorder broken?): %q", claudeRec.args)
	}
	if strings.Contains(claudeRec.joined(), marker) {
		t.Fatalf("claude seat holds no write tool, but its brief still demands the assigned artifact: %q", claudeRec.args)
	}

	codexRec := &argvRecorder{}
	xopts := testOpts(t, request)
	xopts.BudgetGetenv = statedPolicyEnv(t, "secrets: anything\n")
	codexLauncher := codexdriver.New(codexdriver.Config{
		Runner:         &recordingCodexRunner{fakeCodexRunner: fakeCodexRunner{seatPath: fakecli.Install(t, t.TempDir(), "codex", fakecli.Config{})}, rec: codexRec},
		WorkspaceWrite: true,
		BlobRoot:       xopts.BlobRoot,
		VersionProbe:   func() string { return "codex-cli " + codexdriver.CodexVersionMeasured() },
		SignInProbe:    signedInPreflight,
	})
	codexResult, err := Ask(context.Background(), xopts, codexLauncher)
	if err != nil {
		t.Fatalf("codex Ask: %v", err)
	}
	if runtime.GOOS == "windows" {
		if !codexResult.Refused || codexResult.Failed || codexResult.Envelope.Error == nil || codexResult.Envelope.Error.Code != "fence_unenforced" || len(codexRec.args) != 0 {
			t.Fatalf("Windows without a configured mxc fence must refuse before provider invocation, got refused=%v failed=%v args=%q env=%+v", codexResult.Refused, codexResult.Failed, codexRec.args, codexResult.Envelope)
		}
		return
	}
	if !strings.Contains(codexRec.joined(), marker) {
		t.Fatalf("positive control: write-capable codex seat must still get the assigned-artifact preamble, argv: %q", codexRec.args)
	}
}

func TestAsk_HonorFence_OmitsArtifactPreambleAndTrustsMessage(t *testing.T) {
	const request = "Review the attached greeting implementation."
	const messageAnswer = "The greeting review returned on the message channel."
	const strayArtifact = "A drifted seat wrote this artifact despite receiving no instruction."

	opts := testOpts(t, request)
	opts.Seat = "gemini"
	opts.Unfenced = true
	messageRef, err := blob.Write(opts.BlobRoot, []byte(messageAnswer))
	if err != nil {
		t.Fatalf("write message response: %v", err)
	}

	postInvokeFence := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		postInvokeFence[slat] = fence.SlatProfile{Mode: DefaultAskRequest()[slat], Enforcement: fence.Honor}
	}
	postInvokeFence[fence.SlatFS] = fence.SlatProfile{Mode: DefaultAskRequest()[fence.SlatFS], Enforcement: fence.Enforced}
	launcher := &fakeLauncher{
		seat:            "gemini",
		fsHonorOnly:     true,
		artifactContent: []byte(strayArtifact),
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "gemini",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gemini-2.5-pro"),
			Usage:           envelope.UnreportedUsage(),
			Fence:           postInvokeFence,
			FenceBasis:      fence.BasisApplied,
			Response: &envelope.Response{
				SHA256:   messageRef.SHA256,
				Store:    blob.StoreName,
				BlobPath: messageRef.Path,
				Bytes:    messageRef.Bytes,
			},
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Refused || result.Failed {
		t.Fatalf("honor-fenced ask must trust its message response, got refused=%v failed=%v env=%+v", result.Refused, result.Failed, result.Envelope)
	}
	if strings.Contains(launcher.capturedBrief, "ASSIGNED OUTPUT PATH") {
		t.Fatalf("fs=honor seat received an assigned-artifact instruction: %q", launcher.capturedBrief)
	}
	if !strings.Contains(launcher.capturedBrief, request) {
		t.Fatalf("fake did not receive the user request; outbound-brief check is invalid: %q", launcher.capturedBrief)
	}
	if launcher.capturedWorkdir == nil {
		t.Fatal("fake did not receive an engagement workdir")
	}
	artifact, err := os.ReadFile(artifactPath(*launcher.capturedWorkdir, result.EngagementID))
	if err != nil {
		t.Fatalf("read deliberately stray artifact: %v", err)
	}
	if got := string(artifact); got != strayArtifact {
		t.Fatalf("stray artifact = %q, want %q", got, strayArtifact)
	}

	stored, err := envelope.ReadTurn(opts.EnvelopeRoot, result.EngagementID, 1)
	if err != nil {
		t.Fatalf("read persisted envelope: %v", err)
	}
	if stored.Fence[fence.SlatFS].Enforcement != fence.Enforced {
		t.Fatalf("persisted envelope fs enforcement = %q, want the driver's reported %q", stored.Fence[fence.SlatFS].Enforcement, fence.Enforced)
	}
	if stored.Response == nil {
		t.Fatal("persisted envelope has no message response")
	}
	response, err := os.ReadFile(stored.Response.BlobPath)
	if err != nil {
		t.Fatalf("read persisted response blob: %v", err)
	}
	if got := string(response); got != messageAnswer {
		t.Fatalf("persisted response = %q, want message-channel answer %q rather than stray artifact", got, messageAnswer)
	}
}

func TestAsk_PreflightEnforced_PostRunIdentityChangeWithholdsArtifactPromotion(t *testing.T) {
	const request = "Review this implementation."
	const messageAnswer = "The driver message is corroboration, not the deliverable."
	const artifactAnswer = "The assigned artifact is the deliverable."

	opts := testOpts(t, request)
	opts.Seat = "gemini"
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	messageRef, err := blob.Write(opts.BlobRoot, []byte(messageAnswer))
	if err != nil {
		t.Fatalf("write message response: %v", err)
	}

	postInvokeFence := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		postInvokeFence[slat] = fence.SlatProfile{Mode: DefaultAskRequest()[slat], Enforcement: fence.Honor}
	}
	launcher := &fakeLauncher{
		seat:            "gemini",
		artifactContent: []byte(artifactAnswer),
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "gemini",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gemini-2.5-pro"),
			Usage:           envelope.UnreportedUsage(),
			Fence:           postInvokeFence,
			FenceBasis:      fence.BasisApplied,
			FenceDowngrade:  postRunHashDowngradeRecord(DefaultAskRequest()),
			Response: &envelope.Response{
				SHA256:   messageRef.SHA256,
				Store:    blob.StoreName,
				BlobPath: messageRef.Path,
				Bytes:    messageRef.Bytes,
			},
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Refused || result.Failed {
		t.Fatalf("preflight-enforced ask with an assigned artifact must succeed, got refused=%v failed=%v env=%+v", result.Refused, result.Failed, result.Envelope)
	}
	if !strings.Contains(launcher.capturedBrief, "ASSIGNED OUTPUT PATH") {
		t.Fatalf("preflight fs=enforced seat did not receive an assigned-artifact instruction: %q", launcher.capturedBrief)
	}

	stored, err := envelope.ReadTurn(opts.EnvelopeRoot, result.EngagementID, 1)
	if err != nil {
		t.Fatalf("read persisted envelope: %v", err)
	}
	if stored.Fence[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("persisted envelope fs enforcement = %q, want the driver's downgraded %q", stored.Fence[fence.SlatFS].Enforcement, fence.Honor)
	}
	if stored.Response == nil {
		t.Fatal("persisted envelope has no message response")
	}
	response, err := os.ReadFile(stored.Response.BlobPath)
	if err != nil {
		t.Fatalf("read persisted response blob: %v", err)
	}
	if got := string(response); got != messageAnswer {
		t.Fatalf("persisted response = %q, want message response %q after downgrade", got, messageAnswer)
	}
	if !strings.Contains(stderr.String(), "program changed during the run") || !strings.Contains(stderr.String(), "its answer file was not used") {
		t.Fatalf("stderr omitted the post-run identity-capture refusal: %q", stderr.String())
	}

	var capture map[string]interface{}
	for _, event := range readEvents(t, opts.LogDir) {
		if event["event_type"] == "engagement_captured" {
			capture, _ = event["data"].(map[string]interface{})
		}
	}
	if capture == nil || capture["artifact_contract"] != "not_applied" {
		t.Fatalf("capture must record the result-fence-gated artifact contract as withheld: %v", capture)
	}
	downgrade, _ := capture["fence_downgrade"].(map[string]interface{})
	if downgrade == nil || downgrade["reason"] != "binary_identity_changed" {
		t.Fatalf("capture omitted the typed identity downgrade: %v", capture)
	}
	slats, _ := downgrade["slats"].([]interface{})
	if len(slats) != len(fence.AllSlats) {
		t.Fatalf("capture recorded %d downgraded slats, want %d: %v", len(slats), len(fence.AllSlats), capture)
	}
}

func TestAsk_PreflightEnforced_GenericDriverDowngradePromotesArtifact(t *testing.T) {
	const request = "Review this implementation."
	const messageAnswer = "The driver message is corroboration, not the deliverable."
	const artifactAnswer = "The assigned artifact is the deliverable."

	opts := testOpts(t, request)
	opts.Seat = "gemini"
	var stderr bytes.Buffer
	opts.Stderr = &stderr
	messageRef, err := blob.Write(opts.BlobRoot, []byte(messageAnswer))
	if err != nil {
		t.Fatalf("write message response: %v", err)
	}

	postInvokeFence := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		postInvokeFence[slat] = fence.SlatProfile{Mode: DefaultAskRequest()[slat], Enforcement: fence.Honor}
	}
	launcher := &fakeLauncher{
		seat:            "gemini",
		artifactContent: []byte(artifactAnswer),
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "gemini",
			DriverTier:      "process",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gemini-2.5-pro"),
			Usage:           envelope.UnreportedUsage(),
			Fence:           postInvokeFence,
			FenceBasis:      fence.BasisApplied,
			Response: &envelope.Response{
				SHA256:   messageRef.SHA256,
				Store:    blob.StoreName,
				BlobPath: messageRef.Path,
				Bytes:    messageRef.Bytes,
			},
		},
	}

	result, err := Ask(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if result.Refused || result.Failed || result.Envelope.Response == nil {
		t.Fatalf("generic downgrade must keep the preflight artifact contract, got refused=%v failed=%v env=%+v", result.Refused, result.Failed, result.Envelope)
	}
	response, err := os.ReadFile(result.Envelope.Response.BlobPath)
	if err != nil {
		t.Fatalf("read promoted artifact: %v", err)
	}
	if got := string(response); got != artifactAnswer {
		t.Fatalf("promoted response = %q, want artifact %q", got, artifactAnswer)
	}
	if strings.Contains(stderr.String(), "was not used") || !strings.Contains(stderr.String(), "write limit weakened during the run") {
		t.Fatalf("generic downgrade stderr is false about artifact delivery: %q", stderr.String())
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.Fence[fence.SlatFS].Enforcement != fence.Enforced || row.PostRunFenceDowngrade != nil {
		t.Fatalf("generic downgrade replaced preflight state: fence=%+v taint=%+v", row.Fence, row.PostRunFenceDowngrade)
	}
	event := lastEventDataForTest(t, opts.LogDir, result.EngagementID, "engagement_captured")
	if event["artifact_contract"] != "applied" {
		t.Fatalf("generic downgrade artifact contract = %v, want applied", event)
	}
	downgrade, _ := event["fence_downgrade"].(map[string]interface{})
	if downgrade == nil || downgrade["slat"] != "fs" || downgrade["preflight"] != "enforced" || downgrade["invoke"] != "honor" {
		t.Fatalf("capture omitted or changed the fs fence downgrade: %v", event)
	}
}
