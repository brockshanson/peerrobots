package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

type usageStatusCodexRunner struct{ seatPath string }

func (r usageStatusCodexRunner) SeatExecutable(string) string { return r.seatPath }

func (usageStatusCodexRunner) Run(_ context.Context, _ string, args []string, _ string, _ []string, _ *bytes.Buffer, tap *provstream.Tap, pidCB func(int)) ([]byte, error) {
	if pidCB != nil {
		pidCB(5151)
	}
	if len(args) > 0 {
		if m := resultFileLinePattern.FindStringSubmatch(args[len(args)-1]); m != nil {
			_ = os.WriteFile(m[1], []byte("done\n"), 0o644)
		}
	}
	stream := []byte(`{"type":"thread.started","thread_id":"t1"}
{"type":"turn.started"}
{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"done"}}
{"type":"turn.completed","usage":{"input_tokens":40,"cached_input_tokens":10,"output_tokens":20,"reasoning_output_tokens":5}}
`)
	if tap != nil {
		return provstream.CopyAndTap(bytes.NewReader(stream), tap)
	}
	return stream, nil
}

type searchedHire struct{ *codexdriver.Driver }

func (d searchedHire) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, err := d.Driver.Invoke(ctx, e, brief)
	if env != nil {
		env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeSearchedThroughPeer, Message: "searched through gemini"})
	}
	return env, err
}

func TestHireCommand_StatusSurfacesRunningTokenUsage(t *testing.T) {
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
		return searchedHire{codexdriver.New(codexdriver.Config{
			Runner:         usageStatusCodexRunner{seatPath: fakecli.Install(t, t.TempDir(), "codex", fakecli.Config{})},
			WorkspaceWrite: true,
			BlobRoot:       h.blobRoot,
			Stderr:         stderr,
			SignInProbe:    signedInDriverPreflight,
		})}, model, effort, nil
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runHire([]string{"codex", "do the thing"}, stdout, stderr); code != exitOK {
		_ = stderr.Sync()
		t.Fatalf("peer hire exit = %d, want %d; stderr=%s", code, exitOK, readFile(t, stderr.Name()))
	}
	_ = stderr.Sync()
	stderrText := readFile(t, stderr.Name())
	if !strings.Contains(stderrText, "peer: searched through gemini") {
		t.Errorf("a hire does not say who searched for it: %s", stderrText)
	}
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
			RunningUsage *struct {
				TokensIn        int64  `json:"tokens_in"`
				TokensOut       int64  `json:"tokens_out"`
				ThinkingTokens  int64  `json:"thinking_tokens"`
				CacheReadTokens int64  `json:"cache_read_tokens"`
				Source          string `json:"source"`
			} `json:"running_usage"`
		} `json:"rows"`
	}
	jsonText := readFile(t, jsonStdout.Name())
	if err := json.Unmarshal([]byte(jsonText), &report); err != nil {
		t.Fatalf("decode peer status --json output: %v\nraw: %s", err, jsonText)
	}
	if len(report.Rows) != 1 {
		t.Fatalf("peer status --json rows = %d, want 1:\n%s", len(report.Rows), jsonText)
	}
	usage := report.Rows[0].RunningUsage
	if usage == nil {
		t.Fatalf("peer status --json running_usage is absent for a hire that streamed two turn.completed lines:\n%s", jsonText)
	}
	if usage.TokensIn != 40 || usage.TokensOut != 20 || usage.ThinkingTokens != 5 || usage.CacheReadTokens != 10 {
		t.Fatalf("running_usage = %+v, want codex's own turn.completed usage {40 20 5 10}", usage)
	}
	if usage.Source != "turn_completed" {
		t.Fatalf("running_usage.source = %q, want turn_completed", usage.Source)
	}

	textStdout, textStderr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{engagementID, "--verbose"}, textStdout, textStderr); code != exitOK {
		_ = textStderr.Sync()
		t.Fatalf("peer status (text) exit = %d; stderr=%s", code, readFile(t, textStderr.Name()))
	}
	_ = textStdout.Sync()
	textOut := readFile(t, textStdout.Name())
	if !strings.Contains(textOut, "tokens_running: in=40 out=20 thinking=5 cache_read=10") {
		t.Fatalf("peer status text output does not show the running token usage; got:\n%s", textOut)
	}
	if !strings.Contains(textOut, "as reported by the agent, source turn_completed") {
		t.Fatalf("peer status text output does not label running tokens as the seat's own testimony with its source; got:\n%s", textOut)
	}
}
