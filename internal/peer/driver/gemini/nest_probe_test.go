package gemini

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func fakeNestProber(r nestProbeResult) nestProber {
	return func() nestProbeResult { return r }
}

func TestSandboxNestProbe_RealSeatBinariesOptIn(t *testing.T) {
	requireRealSeatBinaries(t, "sandbox-exec nest probe")
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec nest probe is darwin-only")
	}
	result := runSandboxNestProbe("darwin")
	if !result.Single.Ran || !result.Two.Ran {
		t.Fatalf("sandbox-exec nest probe did not run both legs: %+v", result)
	}
}

func TestCheckNestRefusal_MutationTable(t *testing.T) {
	cases := []struct {
		name           string
		result         nestProbeResult
		wantVerified   bool
		wantHardRefuse bool
	}{
		{
			name:           "rc 71: refused — HardRefuse, not merely degraded",
			result:         nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: 71, Ran: true}},
			wantVerified:   false,
			wantHardRefuse: true,
		},
		{
			name:         "rc 0: this host allows the single-level control — verified, no refusal",
			result:       nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: 0, Ran: true}},
			wantVerified: true,
		},
		{
			name:         "some OTHER non-zero rc: not the specific refusal code, never mapped to refused",
			result:       nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: 1, Ran: true}},
			wantVerified: true,
		},
		{
			name:         "probe could not run at all (sandbox-exec missing): environment absence, not a refusal",
			result:       nestProbeResult{Platform: "darwin", Single: nestProbeLeg{Ran: false, Err: errors.New("exec: \"sandbox-exec\": executable file not found in $PATH")}},
			wantVerified: true,
		},
		{
			name:         "non-darwin: no probe ran at all (zero value) — no probe, no change",
			result:       nestProbeResult{},
			wantVerified: true,
		},
		{
			name:         "two-level result is NEVER a verdict input, even when it alone reads rc 71",
			result:       nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: 0, Ran: true}, Two: nestProbeLeg{RC: 71, Ran: true}},
			wantVerified: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkNestRefusal(fakeNestProber(tc.result))
			if got.Verified != tc.wantVerified {
				t.Errorf("Verified = %v, want %v (verdict=%+v)", got.Verified, tc.wantVerified, got)
			}
			if got.HardRefuse != tc.wantHardRefuse {
				t.Errorf("HardRefuse = %v, want %v (verdict=%+v)", got.HardRefuse, tc.wantHardRefuse, got)
			}
			if !tc.wantVerified && got.Reason == "" {
				t.Errorf("an unverified verdict must name a reason, got empty string")
			}
		})
	}
}

func TestCheckNestRefusal_NilProberFallsBackToDefault(t *testing.T) {
	orig := defaultNestProber
	defaultNestProber = fakeNestProber(nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: 0, Ran: true}})
	defer func() { defaultNestProber = orig }()

	got := checkNestRefusal(nil)
	if !got.Verified {
		t.Fatalf("checkNestRefusal(nil) = %+v, want Verified (the substituted default reads rc 0)", got)
	}
}

func TestDriverNestProber_BareDriverKeepsRealDefault(t *testing.T) {
	orig := defaultNestProber
	calls := 0
	want := nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: 71, Ran: true}}
	defaultNestProber = func() nestProbeResult { calls++; return want }
	defer func() { defaultNestProber = orig }()
	got := New(Config{}).nestProber()()
	if got != want || calls != 1 {
		t.Fatalf("bare default=%+v calls=%d", got, calls)
	}
}

func TestDriverNestProber_ExplicitOverrideWins(t *testing.T) {
	want := nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: 71, Ran: true}}
	d := newTestDriver(Config{NestProber: fakeNestProber(want)})
	got := d.nestProber()()
	if got != want {
		t.Fatalf("Driver.nestProber() = %+v, want the injected fake's result %+v", got, want)
	}
}

func TestNestProbeDiagnostic(t *testing.T) {
	cases := []struct {
		name     string
		result   nestProbeResult
		wantText func(string) bool
	}{
		{
			name:     "non-darwin: nothing to record",
			result:   nestProbeResult{},
			wantText: func(s string) bool { return s == "" },
		},
		{
			name:   "two-level probe could not run: named as environment absence",
			result: nestProbeResult{Platform: "darwin", Two: nestProbeLeg{Ran: false, Err: errors.New("boom")}},
			wantText: func(s string) bool {
				return s != "" && strings.Contains(s, "boom") && strings.Contains(s, "did not run")
			},
		},
		{
			name:     "two-level rc 71: REFUSED, recorded",
			result:   nestProbeResult{Platform: "darwin", Two: nestProbeLeg{RC: 71, Ran: true}},
			wantText: func(s string) bool { return strings.Contains(s, "REFUSED") && strings.Contains(s, "71") },
		},
		{
			name:   "two-level rc 0: ALLOWED but explicitly NOT widened into anything",
			result: nestProbeResult{Platform: "darwin", Two: nestProbeLeg{RC: 0, Ran: true}},
			wantText: func(s string) bool {
				return strings.Contains(s, "ALLOWED") && strings.Contains(s, "NOT silently widened")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nestProbeDiagnostic(tc.result)
			if !tc.wantText(got) {
				t.Errorf("nestProbeDiagnostic(%+v) = %q, failed predicate", tc.result, got)
			}
		})
	}
}

func TestDetectSandboxApplyRefusal(t *testing.T) {
	const sig = sandboxApplyRefusalSignature

	cases := []struct {
		name             string
		response, err, e string
		wantDetection    sandboxApplyDetection
		wantPayload      string
	}{
		{
			name:          "signature ONLY in Response is SOFT — spoofable model text, never reclassifies alone",
			response:      "ran the command\n" + sig + "\nexit 71",
			wantDetection: sandboxApplySoft,
			wantPayload:   "ran the command\n" + sig + "\nexit 71",
		},
		{
			name:          "signature in agy's Error field on a non-SUCCESS status is HARD",
			err:           "spawn failed: " + sig,
			wantDetection: sandboxApplyHard,
			wantPayload:   "spawn failed: " + sig,
		},
		{
			name:          "signature in stderr only is HARD",
			e:             sig,
			wantDetection: sandboxApplyHard,
			wantPayload:   sig,
		},
		{
			name:          "signature in BOTH Response and stderr: HARD wins — the model's own quoting of it does not water down real kernel evidence",
			response:      "the model quoted: " + sig,
			e:             sig,
			wantDetection: sandboxApplyHard,
			wantPayload:   sig,
		},
		{
			name:          "no signature anywhere: not detected",
			response:      "a completely normal answer",
			err:           "",
			e:             "some other stderr noise",
			wantDetection: sandboxApplyNotDetected,
		},
		{
			name:          "a model merely TALKING about sandboxing must not trip the classifier — this is not the phrase",
			response:      "I ran your command inside a sandbox and it succeeded.",
			wantDetection: sandboxApplyNotDetected,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, detection := detectSandboxApplyRefusal(tc.response, tc.err, tc.e)
			if detection != tc.wantDetection {
				t.Fatalf("detection = %v, want %v", detection, tc.wantDetection)
			}
			if detection != sandboxApplyNotDetected && payload != tc.wantPayload {
				t.Errorf("payload = %q, want %q", payload, tc.wantPayload)
			}
		})
	}
}

func TestInvoke_SandboxApplySignature_ResponseOnly_StaysSuccessWithWarning(t *testing.T) {
	root := t.TempDir()
	response := "Sure — that error means: " + sandboxApplyRefusalSignature + " (a macOS Seatbelt nesting failure)."
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(fmt.Sprintf(`{"conversation_id":"conv-1","status":"SUCCESS","response":%q}`, response))},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "what does this sandbox-exec error mean?")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("Status = %q, want %q — a Response-only match (spoofable model text) must NOT change status", env.Status, envelope.StatusSuccess)
	}
	if env.Error != nil {
		t.Fatalf("Error = %+v, want nil", env.Error)
	}
	found := false
	for _, w := range env.Warnings {
		if w.Code == warningCodeSandboxApplyPossible {
			found = true
		}
	}
	if !found {
		t.Fatalf("Warnings = %+v, want one carrying code %q", env.Warnings, warningCodeSandboxApplyPossible)
	}
	if env.Response == nil {
		t.Fatalf("Response is nil — the model's real answer must still be kept")
	}
	got, rerr := os.ReadFile(env.Response.BlobPath)
	if rerr != nil {
		t.Fatalf("could not read back the response blob: %v", rerr)
	}
	if string(got) != response {
		t.Errorf("preserved response = %q, want %q", got, response)
	}
}

func TestInvoke_SandboxApplySignature_Stderr_Reclassifies(t *testing.T) {
	root := t.TempDir()
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"an ordinary answer"}`), stderr: sandboxApplyRefusalSignature},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "run the sandboxed shell tool")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want %q — a stderr match is hard evidence and must reclassify", env.Status, envelope.StatusError)
	}
	if env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("Error = %+v, want code driver_contract_violation", env.Error)
	}
	if env.Response == nil {
		t.Fatalf("Response is nil — the payload was discarded instead of kept on the envelope")
	}
	got, rerr := os.ReadFile(env.Response.BlobPath)
	if rerr != nil {
		t.Fatalf("could not read back the preserved payload blob: %v", rerr)
	}
	if string(got) != sandboxApplyRefusalSignature {
		t.Errorf("preserved payload = %q, want %q", got, sandboxApplyRefusalSignature)
	}
}

func TestInvoke_SandboxApplySignature_AgyError_Reclassifies(t *testing.T) {
	root := t.TempDir()
	agyErr := "spawn failed: " + sandboxApplyRefusalSignature
	d := newTestDriver(Config{
		Runner:   &fakeRunner{stdout: []byte(fmt.Sprintf(`{"status":"ERROR","error":%q}`, agyErr))},
		BlobRoot: filepath.Join(root, "blobs"),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "run the sandboxed shell tool")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError {
		t.Fatalf("Status = %q, want %q — an agy Error-field match is hard evidence and must reclassify", env.Status, envelope.StatusError)
	}
	if env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("Error = %+v, want code driver_contract_violation", env.Error)
	}
	if env.Response == nil {
		t.Fatalf("Response is nil — the payload was discarded instead of kept on the envelope")
	}
	got, rerr := os.ReadFile(env.Response.BlobPath)
	if rerr != nil {
		t.Fatalf("could not read back the preserved payload blob: %v", rerr)
	}
	if string(got) != agyErr {
		t.Errorf("preserved payload = %q, want %q", got, agyErr)
	}
}

func TestInvoke_NestRefusal_HardRefusesBeforeSpawn(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"should never be reached"}`)}
	d := newTestDriver(Config{
		Runner:     runner,
		BlobRoot:   filepath.Join(root, "blobs"),
		NestProber: fakeNestProber(nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: nestSandboxApplyRefusedRC, Ran: true}}),
	})
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("env = %+v, want status=error code=driver_contract_violation", env)
	}
	if runner.gotArgs != nil {
		t.Fatalf("Runner.Run was invoked (gotArgs=%v) — the nest refusal must fail closed BEFORE any agy spawn", runner.gotArgs)
	}
}

func TestClaimVerdict_NestRefusal_DegradesFenceToHonor(t *testing.T) {
	d := newTestDriver(Config{
		NestProber: fakeNestProber(nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: nestSandboxApplyRefusedRC, Ran: true}}),
	})
	verdict := d.claimVerdict()
	if verdict.Verified {
		t.Fatalf("claimVerdict() = %+v, want Verified=false — a nest refusal must not leave the rehearsed fence looking backed", verdict)
	}
	if !strings.Contains(verdict.Reason, "already inside a macOS Seatbelt") {
		t.Errorf("Reason = %q, does not name the nest refusal", verdict.Reason)
	}
	if advice := d.LimitAdvice(); !strings.Contains(advice, "Run peer outside it") {
		t.Errorf("advice = %q", advice)
	}

	ceil := deriveGeminiCeiling(agyVersionMeasured, verdict, true, shippedPlatform)
	for _, slat := range fence.AllSlats {
		cell := ceil[slat]
		if cell.Enforcement != fence.Honor {
			t.Errorf("slat %q enforcement = %q, want honor — a nest-refused verdict must degrade the whole ceiling", slat, cell.Enforcement)
		}
		if cell.HonorReason != fence.ReasonUnmeasured {
			t.Errorf("slat %q honor_reason = %q, want %q", slat, cell.HonorReason, fence.ReasonUnmeasured)
		}
	}
}

func TestFinalizeFence_NestRefusalWinsOverEarlierSoftFailure(t *testing.T) {
	root := t.TempDir()
	addDir := t.TempDir()
	d := newTestDriver(Config{
		BlobRoot:       filepath.Join(root, "blobs"),
		WorkspaceWrite: true,
		NestProber:     fakeNestProber(nestProbeResult{Platform: "darwin", Single: nestProbeLeg{RC: nestSandboxApplyRefusedRC, Ran: true}}),
	})
	sh, err := d.prepareFence(addDir)
	if err != nil {
		t.Fatalf("prepareFence: %v", err)
	}
	defer sh.Close()

	mismatchedMode := fenceReadOnly
	agyArgs := fenceRelevantArgs(mismatchedMode, addDir, sh.AgentID)
	spawn := outerSpawn{Path: "agy", Args: agyArgs}

	_, verdict := d.finalizeFence(agyArgs, mismatchedMode, sh, addDir, spawn)
	if verdict.Verified {
		t.Fatalf("verdict = %+v, want Verified=false", verdict)
	}
	if !verdict.HardRefuse {
		t.Fatalf("verdict = %+v, want HardRefuse=true — the nest refusal must win over the earlier soft posture-mismatch failure, not be hidden behind it", verdict)
	}
	if !strings.Contains(verdict.Reason, "already inside a macOS Seatbelt") {
		t.Errorf("Reason = %q, still names the earlier soft failure instead of the nest refusal that must win", verdict.Reason)
	}
}

func TestNestProberInstanceInjectionDoesNotChangeBareDefault(t *testing.T) {
	prior := defaultNestProber
	defer func() { defaultNestProber = prior }()
	defaultResult := nestProbeResult{Platform: "sentinel-default"}
	defaultNestProber = func() nestProbeResult { return defaultResult }
	configured := New(Config{})
	other := New(Config{})
	injected := nestProbeResult{Platform: "sentinel-instance", Single: nestProbeLeg{Ran: true, RC: 71}}
	configured.SetNestProber(fakeNestProber(injected))
	if got := configured.nestProber()(); got != injected {
		t.Fatalf("instance override=%+v", got)
	}
	if got := other.nestProber()(); got != defaultResult {
		t.Fatalf("injection changed another driver: %+v", got)
	}
	configured.SetNestProber(nil)
	if got := configured.nestProber()(); got != defaultResult {
		t.Fatalf("nil did not restore real default: %+v", got)
	}
}
