// hire_telemetry_test.go pins the hire-telemetry fix: before this fix,
// invokeHireVoice never called EnableTelemetry, so a hire's event log held
// nothing but lease_renewed heartbeats for the whole run — exactly the
// "turns 0, no events" `peer status` picture the bead reported against a
// real 23-minute, 118-tool-call hire. This uses the real codex.Driver (the
// same one askseat.ResolveHireLauncher wires for hire), with only the
// Runner faked, so the telemetry path under test is production code, not
// a test double.
package engage

import (
	"bytes"
	"context"
	"os"
	"regexp"
	"runtime"
	"testing"

	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

var resultFileLine = regexp.MustCompile(`(?m)^  (\S+\.result)$`)

func testedCodex() string {
	if runtime.GOOS == "windows" {
		return "codex-cli " + codexdriver.CodexVersionMeasuredWindows()
	}
	return "codex-cli " + codexdriver.CodexVersionMeasured()
}

type hireTelemetryCodexRunner struct{ seatPath string }

func (r hireTelemetryCodexRunner) SeatExecutable(string) string { return r.seatPath }

func (hireTelemetryCodexRunner) Run(_ context.Context, _ string, args []string, _ string, _ []string, _ *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	if pidCB != nil {
		pidCB(5150)
	}
	if len(args) > 0 {
		brief := args[len(args)-1]
		if m := resultFileLine.FindStringSubmatch(brief); m != nil {
			_ = os.WriteFile(m[1], []byte("ls output: alpha.txt\n"), 0o644)
		}
	}
	stream := []byte(`{"type":"thread.started","thread_id":"t1"}
{"type":"turn.started"}
{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"running ls"}}
{"type":"item.started","item":{"id":"item_1","type":"command_execution","command":"/bin/zsh -lc ls","aggregated_output":"","exit_code":null,"status":"in_progress"}}
{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"/bin/zsh -lc ls","aggregated_output":"alpha.txt\n","exit_code":0,"status":"completed"}}
{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"ls output: alpha.txt"}}
{"type":"turn.completed","usage":{}}
`)
	if tap != nil {
		return provstream.CopyAndTap(bytes.NewReader(stream), tap)
	}
	return stream, nil
}

func TestHire_Codex_RealDriver_TelemetryLandsInEventLog(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Getenv = statedPolicyEnv(t, "secrets: anything\n")
	launcher := codexdriver.New(codexdriver.Config{
		Runner:         hireTelemetryCodexRunner{seatPath: fakecli.Install(t, t.TempDir(), "codex", fakecli.Config{})},
		VersionProbe:   testedCodex,
		WorkspaceWrite: true,
		BlobRoot:       opts.BlobRoot,
		SignInProbe:    signedInPreflight,
	})

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if len(result.Voices) != 1 {
		t.Fatalf("expected 1 voice, got %d", len(result.Voices))
	}
	v := result.Voices[0]
	if v.Failed || v.Refused {
		t.Fatalf("expected success, got failed=%v refused=%v envelope=%+v", v.Failed, v.Refused, v.Envelope)
	}

	events := readEvents(t, opts.LogDir)
	var sawPre, sawPost, sawCaptured bool
	var coverageLinesSeen float64
	for _, ev := range events {
		switch ev["event_type"] {
		case "tool_use_pre":
			sawPre = true
		case "tool_use_post":
			sawPost = true
		case "engagement_captured":
			sawCaptured = true
			if data, ok := ev["data"].(map[string]interface{}); ok {
				if cov, ok := data["parse_coverage"].(map[string]interface{}); ok {
					coverageLinesSeen, _ = cov["lines_seen"].(float64)
				}
			}
		}
	}
	if !sawPre {
		t.Fatal("no tool_use_pre event in the hire's event log — EnableTelemetry wiring did not fire for hire")
	}
	if !sawPost {
		t.Fatal("no tool_use_post event in the hire's event log")
	}
	if !sawCaptured {
		t.Fatal("no engagement_captured event in the hire's event log")
	}
	if coverageLinesSeen == 0 {
		t.Fatal("engagement_captured.data.parse_coverage missing or empty — hire's harvest did not merge TelemetryCoverage the way ask's does")
	}
}

func TestHire_NonTelemetryLauncher_StillWorks(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	result, err := Hire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("Hire: %v", err)
	}
	if result.Voices[0].Failed || result.Voices[0].Refused {
		t.Fatalf("expected success with a non-telemetry launcher, got %+v", result.Voices[0])
	}
}
