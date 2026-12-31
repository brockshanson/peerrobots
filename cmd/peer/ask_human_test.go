package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

type humanAskLauncher struct {
	driver.Launcher
	answer   string
	observed *string
	elapsed  time.Duration
	thread   string
}

func (l humanAskLauncher) Invoke(_ context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	if err := os.WriteFile(filepath.Join(*e.Workdir, e.EngagementID+".result"), []byte(l.answer), 0600); err != nil {
		return nil, err
	}
	ref, err := blob.Write(os.Getenv("PEER_BLOB_ROOT"), []byte(l.answer))
	if err != nil {
		return nil, err
	}
	model := envelope.UnverifiedModel(e.ModelRequested)
	if l.observed != nil {
		source := "rollout_turn_context"
		verification := envelope.Observed
		if *l.observed != e.ModelRequested {
			verification = envelope.Mismatch
		}
		model = envelope.Model{Requested: e.ModelRequested, Observed: l.observed, Verification: verification, Source: &source}
	}
	end := time.Now().UTC()
	continuation := envelope.NoneContinuation()
	if l.thread != "" {
		thread := l.thread
		continuation = envelope.Continuation{Kind: "thread", ID: &thread, Scope: envelope.ScopeAnySession}
	}
	return &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn, Seat: string(e.Seat), DriverTier: string(l.Tier()), Status: envelope.StatusSuccess, Continuation: continuation, Model: model, Usage: reportedUsage(1100, 104), Response: &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}, StartedAt: end.Add(-l.elapsed).Format(time.RFC3339), EndedAt: end.Format(time.RFC3339)}, nil
}

func (l humanAskLauncher) Fence(req fence.Request) (fence.Profile, error) {
	profile := make(fence.Profile, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		profile[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Enforced}
	}
	return profile, nil
}

func runHumanAsk(t *testing.T, tty bool, l humanAskLauncher, args ...string) (string, string) {
	t.Helper()
	t.Setenv("COLUMNS", "")
	_, out, errout, _ := briefHarness(t, false, "")
	resolveAskLauncher = func(seat, explicit, effort string, _ func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		launcher, model, resolvedEffort, err := askseat.ResolveLauncher(seat, explicit, effort, func(string) string { return "" }, stderr)
		if err != nil {
			return nil, "", "", err
		}
		if c, ok := launcher.(*codexdriver.Driver); ok {
			c.SetVersionProbe(func() string { return "" })
		}
		l.Launcher = launcher
		return l, model, resolvedEffort, nil
	}
	orig := isTerminal
	isTerminal = func(*os.File) bool { return tty }
	t.Cleanup(func() { isTerminal = orig })
	t.Cleanup(func() { askPrintsFindings = false })
	if code := run(append([]string{"ask", "codex"}, args...), out, errout); code != 0 {
		t.Fatalf("ask exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	return readFile(t, out.Name()), readFile(t, errout.Name())
}

const humanAnswer = "I found two correctness bugs in internal/fetch/retry.go.\n"

func strptr(s string) *string { return &s }

func TestAskHumanTerminalLayout(t *testing.T) {
	stdout, stderr := runHumanAsk(t, true, humanAskLauncher{answer: humanAnswer, observed: strptr("gpt-6.1-terra"), elapsed: 38 * time.Second, thread: "thr_1"}, "review retry.go")
	if stdout != humanAnswer {
		t.Fatalf("stdout must stay the answer: %q", stdout)
	}
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if !strings.HasPrefix(lines[0], "codex  gpt-6.1-terra  38s  ") || !strings.Contains(lines[0], "unreviewed") || !strings.Contains(lines[1], strings.Repeat("─", layoutWidth)) {
		t.Fatalf("headline: %q", stderr)
	}
	tail := lines[len(lines)-5:]
	if tail[0] != "1,204 tokens  $0.0016 list  ask 1/24 this hour" || tail[1] != "" || !strings.Contains(tail[2], "peer nudge ") || !strings.HasSuffix(tail[2], ` '<message>'`) || !strings.Contains(tail[3], "peer judge ") || !strings.Contains(tail[4], "peer ack ") {
		t.Fatalf("footer: %q", tail)
	}
	for _, jargon := range []string{"admission", "verification=", "eng_", "turn 1", "delegation"} {
		if strings.Contains(stderr, jargon) {
			t.Fatalf("terminal view leaks %q:\n%s", jargon, stderr)
		}
	}
}

func TestAskHumanModelHeadlines(t *testing.T) {
	for name, tc := range map[string]struct {
		observed *string
		want     string
	}{
		"mismatch":   {strptr("gpt-5.4"), "codex gpt-5.4, asked gpt-6.1-terra <1s "},
		"unverified": {nil, "codex gpt-6.1-terra (unconfirmed) <1s "},
	} {
		t.Run(name, func(t *testing.T) {
			_, stderr := runHumanAsk(t, true, humanAskLauncher{answer: humanAnswer, observed: tc.observed}, "review")
			head := strings.SplitN(stderr, "\n\n", 2)[0]
			if got := strings.Join(strings.Fields(head), " "); !strings.HasPrefix(got, tc.want) {
				t.Fatalf("headline %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAskHumanFindingsReplaceRawBlock(t *testing.T) {
	answer := "Two bugs.\n\n```json\n{\"findings\": [{\"severity\": \"high\", \"file\": \"internal/fetch/retry.go\", \"line\": 42, \"claim\": \"The retry loop never checks ctx.Done().\", \"confidence\": \"high\"}]}\n```\n"
	stdout, stderr := runHumanAsk(t, true, humanAskLauncher{answer: answer, observed: strptr("gpt-6.1-terra")}, "review", "--findings")
	if strings.Contains(stdout, "```json") || !strings.Contains(stdout, "1 finding\n  high  internal/fetch/retry.go:42\n") {
		t.Fatalf("findings view:\n%s", stdout)
	}
	if !strings.Contains(stderr, "answer   \x1b[0mpeer result ") {
		t.Fatalf("footer must point at the full answer:\n%s", stderr)
	}
}

func TestAskHumanOffTerminalKeepsStableLines(t *testing.T) {
	stdout, stderr := runHumanAsk(t, false, humanAskLauncher{answer: humanAnswer, observed: strptr("gpt-6.1-terra")}, "review")
	if stdout != humanAnswer || !strings.HasPrefix(stderr, "peer: codex success, turn 1") || !strings.Contains(stderr, "\npeer: ask admission enforced: 1 of 24 this hour") || !strings.Contains(stderr, "peer ask: read again: peer result dlg_") {
		t.Fatalf("piped output changed:\nstdout=%q\nstderr=%s", stdout, stderr)
	}
}

func TestAskHumanFollowUpWithoutSessionIsAFreshAsk(t *testing.T) {
	_, stderr := runHumanAsk(t, true, humanAskLauncher{answer: humanAnswer, observed: strptr("gpt-6.1-terra")}, "review")
	if !strings.Contains(stderr, `peer ask codex '<message>'`) || strings.Contains(stderr, "peer nudge") {
		t.Fatalf("a seat with no session must not be offered nudge:\n%s", stderr)
	}
}

func TestAskJSONCarriesNextStepsAndFindings(t *testing.T) {
	answer := "ok\n```json\n{\"findings\": [{\"severity\": \"low\", \"file\": null, \"line\": null, \"claim\": \"c\"}]}\n```\n"
	stdout, _ := runHumanAsk(t, false, humanAskLauncher{answer: answer, observed: strptr("gpt-6.1-terra"), thread: "thr_1"}, "review", "--findings", "--json")
	var got struct {
		EngagementID string `json:"engagement_id"`
		Findings     *struct {
			Status   string            `json:"status"`
			Findings []json.RawMessage `json:"findings"`
		} `json:"findings"`
		NextSteps []struct {
			CLI string `json:"cli"`
			MCP *struct {
				Tool      string            `json:"tool"`
				Arguments map[string]string `json:"arguments"`
			} `json:"mcp"`
		} `json:"next_steps"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("%v: %s", err, stdout)
	}
	if got.Findings == nil || got.Findings.Status != "parsed" || len(got.Findings.Findings) != 1 {
		t.Fatalf("findings missing from --json: %s", stdout)
	}
	if len(got.NextSteps) != 4 || !strings.HasPrefix(got.NextSteps[0].CLI, "peer nudge dlg_") || got.NextSteps[1].MCP == nil || got.NextSteps[1].MCP.Tool != "peer_judge" || got.NextSteps[2].MCP == nil || got.NextSteps[2].MCP.Tool != "peer_result" || got.NextSteps[2].MCP.Arguments["id"] != got.EngagementID {
		t.Fatalf("next_steps: %s", stdout)
	}
}
