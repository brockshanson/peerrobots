// hire_telemetry_status_test.go is the CLI-surface half of the fix for a
// hire's event log holding nothing but heartbeats: engage's
// hire_telemetry_test.go already pins that tool_use_pre/post land in the
// event log, but a struct-level check does not prove `peer status` actually
// renders them — the defect shape this repo's reviews keep catching. This
// drives a real (non-detached) `peer hire` end to end, with only the codex
// subprocess faked, then reads the
// result back through the real `peer status --json` and `peer status
// <id>` CLI paths, the same ones an operator or the MCP progress surface
// would poll mid-run.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

var (
	hireVoiceLinePattern  = regexp.MustCompile(`peer: hire voice (\S+) workdir=`)
	resultFileLinePattern = regexp.MustCompile(`(?m)^  (\S.*\.result)$`)
)

type statusTelemetryCodexRunner struct{ seatPath string }

func (r statusTelemetryCodexRunner) SeatExecutable(string) string { return r.seatPath }

func (statusTelemetryCodexRunner) Run(_ context.Context, _ string, args []string, _ string, _ []string, _ *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	if pidCB != nil {
		pidCB(5150)
	}
	if len(args) > 0 {
		if m := resultFileLinePattern.FindStringSubmatch(args[len(args)-1]); m != nil {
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

func TestHireCommand_StatusSurfacesTelemetryEvents(t *testing.T) {
	h := newHireDetachHarness(t)
	t.Chdir(h.repoRoot)
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	t.Setenv("PEER_REGISTRY_ROOT", h.registryRoot)
	t.Setenv("PEER_BLOB_ROOT", h.blobRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", h.envelopeRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", h.logDir)
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	useVendorSandbox(t, config)

	oldResolve := resolveHireLauncher
	t.Cleanup(func() { resolveHireLauncher = oldResolve })
	resolveHireLauncher = func(seat, model, effort string, _ func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		if seat != "codex" {
			t.Fatalf("unexpected seat %q", seat)
		}
		return codexdriver.New(codexdriver.Config{
			Runner:         statusTelemetryCodexRunner{seatPath: fakecli.Install(t, t.TempDir(), "codex", fakecli.Config{})},
			WorkspaceWrite: true,
			BlobRoot:       h.blobRoot,
			Stderr:         stderr,
			SignInProbe:    signedInDriverPreflight,
		}), model, effort, nil
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runHire([]string{"codex", "list the repo"}, stdout, stderr); code != exitOK {
		_ = stderr.Sync()
		t.Fatalf("peer hire exit = %d, want %d; stderr=%s", code, exitOK, readFile(t, stderr.Name()))
	}
	_ = stderr.Sync()
	stderrText := readFile(t, stderr.Name())
	m := hireVoiceLinePattern.FindStringSubmatch(stderrText)
	if m == nil {
		t.Fatalf("could not find a hire voice engagement id in stderr:\n%s", stderrText)
	}
	engagementID := m[1]

	jsonStdout, jsonStderr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{"--json", engagementID}, jsonStdout, jsonStderr); code != exitOK {
		_ = jsonStderr.Sync()
		t.Fatalf("peer status --json exit = %d; stderr=%s", code, readFile(t, jsonStderr.Name()))
	}
	_ = jsonStdout.Sync()
	var report struct {
		Rows []struct {
			LastEventType     string `json:"last_event_type"`
			DecodedEventCount int    `json:"decoded_event_count"`
			RecentCalls       []struct {
				CommandBinary string `json:"command_binary"`
				Outcome       string `json:"outcome"`
			} `json:"recent_calls"`
		} `json:"rows"`
	}
	jsonText := readFile(t, jsonStdout.Name())
	if err := json.Unmarshal([]byte(jsonText), &report); err != nil {
		t.Fatalf("decode peer status --json output: %v\nraw: %s", err, jsonText)
	}
	if len(report.Rows) != 1 {
		t.Fatalf("peer status --json rows = %d, want 1:\n%s", len(report.Rows), jsonText)
	}
	row := report.Rows[0]
	if row.DecodedEventCount == 0 {
		t.Fatalf("peer status --json decoded_event_count = 0 for a hire that streamed tool calls:\n%s", jsonText)
	}
	sawLsCall := false
	for _, c := range row.RecentCalls {
		if c.CommandBinary == "ls" && c.Outcome == "exit_zero" {
			sawLsCall = true
		}
	}
	if !sawLsCall {
		t.Fatalf("peer status --json recent_calls has no completed ls call:\n%s", jsonText)
	}

	textStdout, textStderr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{engagementID, "--verbose"}, textStdout, textStderr); code != exitOK {
		_ = textStderr.Sync()
		t.Fatalf("peer status (text) exit = %d; stderr=%s", code, readFile(t, textStderr.Name()))
	}
	_ = textStdout.Sync()
	textOut := readFile(t, textStdout.Name())
	if strings.Contains(textOut, "events_seen:    0") {
		t.Fatalf("peer status text output reports zero events seen for a hire that streamed tool calls:\n%s", textOut)
	}
	if !strings.Contains(textOut, "call:           ls") {
		t.Fatalf("peer status text output does not show the ls tool call; got:\n%s", textOut)
	}
}

func TestHireCommandRendersSignInPreflightRefusal(t *testing.T) {
	h := newHireDetachHarness(t)
	t.Chdir(h.repoRoot)
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	t.Setenv("PEER_REGISTRY_ROOT", h.registryRoot)
	t.Setenv("PEER_BLOB_ROOT", h.blobRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", h.envelopeRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", h.logDir)

	oldResolve := resolveHireLauncher
	t.Cleanup(func() { resolveHireLauncher = oldResolve })
	resolveHireLauncher = func(seat, model, effort string, _ func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		if seat != "codex" {
			t.Fatalf("unexpected seat %q", seat)
		}
		return codexdriver.New(codexdriver.Config{
			WorkspaceWrite: true,
			BlobRoot:       h.blobRoot,
			Stderr:         stderr,
			SignInProbe: func(context.Context, *driver.Engagement) error {
				return &driver.SignInError{Seat: "codex", Code: driver.SignInNotSignedIn, Message: "codex is not signed in"}
			},
		}), model, effort, nil
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runHire([]string{"codex", "list the repo"}, stdout, stderr); code != exitRefused {
		_ = stderr.Sync()
		t.Fatalf("peer hire exit = %d, want %d; stderr=%s", code, exitRefused, readFile(t, stderr.Name()))
	}
	_ = stderr.Sync()
	if got := readFile(t, stderr.Name()); !strings.Contains(got, "code=sign_in_required") || !strings.Contains(got, "refused=true") {
		t.Fatalf("peer hire did not render the sign-in refusal code: %s", got)
	}
}
