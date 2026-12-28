package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func streamFixture(t *testing.T) []byte {
	t.Helper()
	b, e := os.ReadFile("testdata/streaming/documented.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func fixtureLines(t *testing.T) [][]byte {
	return bytes.Split(bytes.TrimSpace(streamFixture(t)), []byte("\n"))
}

type telemetryRecorder struct {
	mu        sync.Mutex
	events    []provstream.Emission
	release   string
	exited    string
	premature bool
}

func (r *telemetryRecorder) Emit(_ string, typ pevent.EventType, data, metrics map[string]interface{}) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, provstream.Emission{Type: typ, Data: data, Metrics: metrics})
	if r.release != "" && typ == pevent.AgentMessageObserved {
		if _, err := os.Stat(r.exited); err == nil {
			r.premature = true
		}
		err := os.WriteFile(r.release, []byte("observed"), 0600)
		r.release = ""
		return err
	}
	return nil
}
func (r *telemetryRecorder) snapshot() []provstream.Emission {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]provstream.Emission(nil), r.events...)
}

func TestWaveIClaudeMapper_DocumentedBlocks(t *testing.T) {
	m := newTelemetryMapper(t.TempDir())
	lines := fixtureLines(t)
	var emissions []provstream.Emission
	for _, line := range lines {
		emissions = append(emissions, m.Map(line).Emissions...)
	}
	if len(emissions) != 5 || emissions[0].Type != pevent.AgentMessageObserved || emissions[1].Type != pevent.ToolUsePre || emissions[2].Type != pevent.ToolUsePost || emissions[3].Type != pevent.AgentMessageObserved || emissions[4].Type != pevent.TurnUsageObserved {
		t.Fatalf("event sequence: %+v", emissions)
	}
	sum := sha256.Sum256([]byte("Inspecting café."))
	if emissions[0].Data["sha256"] != hex.EncodeToString(sum[:]) || emissions[0].Data["bytes"] != len([]byte("Inspecting café.")) || emissions[0].Data["sequence"] != 1 || emissions[3].Data["sequence"] != 2 {
		t.Fatalf("message evidence: %+v", emissions)
	}
	pre := emissions[1].Data["input"].(map[string]interface{})
	post := emissions[2].Data["input"].(map[string]interface{})
	if !reflect.DeepEqual(pre, post) || pre["tool_use_id"] != "synthetic-tool-1" || pre["tool_name"] != "Read" || pre["tool_input"].(map[string]interface{})["file_path"] != "README.md" {
		t.Fatalf("pair: %+v %+v", pre, post)
	}
	raw := []byte(`"Synthetic file contents"`)
	sum = sha256.Sum256(raw)
	out := emissions[2].Data["output"].(map[string]interface{})
	if out["sha256"] != hex.EncodeToString(sum[:]) || out["bytes"] != len(raw) || out["is_error"] != false {
		t.Fatalf("output evidence: %+v", out)
	}
	if len(emissions[0].Data) != 4 || len(out) != 3 {
		t.Fatal("prose or invented metrics leaked into evidence")
	}
	if len(m.pending) != 0 {
		t.Fatal("tool pair not closed")
	}
}

func TestWaveIClaudeMapper_UsageSnapshotsMatchFixture(t *testing.T) {
	type usage struct {
		Input      int64 `json:"input_tokens"`
		Output     int64 `json:"output_tokens"`
		CacheRead  int64 `json:"cache_read_input_tokens"`
		CacheWrite int64 `json:"cache_creation_input_tokens"`
	}
	type record struct {
		Type    string `json:"type"`
		Usage   *usage `json:"usage"`
		Message *struct {
			ID    string `json:"id"`
			Usage *usage `json:"usage"`
		} `json:"message"`
	}

	stream, err := os.ReadFile("testdata/claude-stream-2.1.283.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	mapper := newTelemetryMapper(t.TempDir())
	lastMessageUsage := map[string]usage{}
	var wantResult *usage
	var streamSnapshots []map[string]int64
	var finalSnapshot map[string]int64
	for _, line := range bytes.Split(bytes.TrimSpace(stream), []byte("\n")) {
		var record record
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record.Type == "result" && record.Usage != nil {
			copy := *record.Usage
			wantResult = &copy
		} else if record.Message != nil && record.Message.Usage != nil {
			copy := *record.Message.Usage
			lastMessageUsage[record.Message.ID] = copy
		}
		for _, emission := range mapper.Map(line).Emissions {
			if emission.Type != pevent.TurnUsageObserved {
				continue
			}
			metrics := map[string]int64{}
			for key, raw := range emission.Metrics {
				value, ok := raw.(int64)
				if !ok {
					t.Fatalf("metric %q = %#v, want int64", key, raw)
				}
				metrics[key] = value
			}
			switch emission.Data["source"] {
			case "stream":
				streamSnapshots = append(streamSnapshots, metrics)
			case "turn_completed":
				finalSnapshot = metrics
			default:
				t.Fatalf("usage source = %q, want stream or turn_completed", emission.Data["source"])
			}
		}
	}
	if wantResult == nil || len(lastMessageUsage) == 0 {
		t.Fatal("vacuity guard: fixture has no message usage")
	}
	if len(streamSnapshots) != 1 || finalSnapshot == nil {
		t.Fatalf("usage snapshots = stream:%#v final:%#v, want one stream snapshot and one result snapshot", streamSnapshots, finalSnapshot)
	}

	wantMidRun := map[string]int64{}
	for _, usage := range lastMessageUsage {
		wantMidRun["tokens_in"] += usage.Input
		wantMidRun["tokens_out"] += usage.Output
		wantMidRun["cache_read_tokens"] += usage.CacheRead
		wantMidRun["cache_write_tokens"] += usage.CacheWrite
	}
	gotMidRun, previous := map[string]int64{}, map[string]int64{}
	for _, snapshot := range streamSnapshots {
		for key, value := range snapshot {
			if value < previous[key] {
				t.Fatalf("stream snapshot regressed %q: previous=%d current=%d", key, previous[key], value)
			}
			gotMidRun[key] += value - previous[key]
			previous[key] = value
		}
	}
	if !reflect.DeepEqual(gotMidRun, wantMidRun) {
		t.Fatalf("mid-run stream increments = %#v, want distinct-message high waters %#v", gotMidRun, wantMidRun)
	}
	wantFinal := map[string]int64{
		"tokens_in":          wantResult.Input,
		"tokens_out":         wantResult.Output,
		"cache_read_tokens":  wantResult.CacheRead,
		"cache_write_tokens": wantResult.CacheWrite,
	}
	if !reflect.DeepEqual(finalSnapshot, wantFinal) {
		t.Fatalf("result snapshot = %#v, want result.usage %#v", finalSnapshot, wantFinal)
	}
	gotRemainder, wantRemainder := map[string]int64{}, map[string]int64{}
	for key, resultValue := range finalSnapshot {
		gotRemainder[key] = resultValue - gotMidRun[key]
		wantRemainder[key] = wantFinal[key] - wantMidRun[key]
	}
	if !reflect.DeepEqual(gotRemainder, wantRemainder) || gotRemainder["tokens_out"] == 0 {
		t.Fatalf("result remainder = %#v, want result.usage minus stream totals %#v", gotRemainder, wantRemainder)
	}
}

func TestWaveIClaudeMapper_UsageSnapshotsAcrossSplitMessageBlocks(t *testing.T) {
	mapper := newTelemetryMapper(t.TempDir())
	first := mapper.Map([]byte(`{"type":"assistant","message":{"id":"msg_split","usage":{"input_tokens":10,"output_tokens":3},"content":[{"type":"text","text":"first"}]}}`))
	second := mapper.Map([]byte(`{"type":"assistant","message":{"id":"msg_split","usage":{"input_tokens":10,"output_tokens":9},"content":[{"type":"tool_use","id":"tool_split","name":"Read","input":{}}]}}`))
	if len(first.Emissions) != 2 || len(second.Emissions) != 2 {
		t.Fatalf("split emissions = first=%+v second=%+v", first, second)
	}
	if first.Emissions[0].Metrics != nil || second.Emissions[0].Metrics != nil {
		t.Fatalf("usage must not be attached to unrelated evidence events: first=%#v second=%#v", first.Emissions[0], second.Emissions[0])
	}
	if first.Emissions[1].Type != pevent.TurnUsageObserved || first.Emissions[1].Data["source"] != "stream" || first.Emissions[1].Metrics["tokens_in"] != int64(10) || first.Emissions[1].Metrics["tokens_out"] != int64(3) {
		t.Fatalf("first stream snapshot = %#v", first.Emissions[1])
	}
	if second.Emissions[1].Type != pevent.TurnUsageObserved || second.Emissions[1].Data["source"] != "stream" || second.Emissions[1].Metrics["tokens_in"] != int64(10) || second.Emissions[1].Metrics["tokens_out"] != int64(9) {
		t.Fatalf("second stream snapshot = %#v, want final message high water", second.Emissions[1])
	}
}

func TestWaveIClaudeMapper_ObservedMessagesArchiveRetrievableBlobs(t *testing.T) {
	blobRoot := t.TempDir()
	m := newTelemetryMapper(blobRoot)
	var digests []string
	for _, line := range fixtureLines(t) {
		for _, em := range m.Map(line).Emissions {
			if em.Type == pevent.AgentMessageObserved {
				d, _ := em.Data["sha256"].(string)
				digests = append(digests, d)
			}
		}
	}
	want := []string{"Inspecting café.", "Synthetic review."}
	if len(digests) != len(want) {
		t.Fatalf("got %d observed messages, want %d", len(digests), len(want))
	}
	for i, d := range digests {
		data, err := blob.ReadResponse(blobRoot, d, "")
		if err != nil {
			t.Fatalf("message %d: archived blob unreadable at its own digest: %v", i, err)
		}
		if string(data) != want[i] {
			t.Fatalf("message %d: archived blob content = %q, want %q", i, data, want[i])
		}
	}
}

func TestWaveIClaudeMapper_AdmissionAndClassification(t *testing.T) {
	m := newTelemetryMapper(t.TempDir())
	cases := []struct {
		line string
		kind provstream.MatchKind
	}{
		{`not-json`, provstream.MatchUnparseable}, {`{}`, provstream.MatchUnparseable}, {`{"type":"assistant"}`, provstream.MatchUnparseable},
		{`{"type":"future","content":"run me"}`, provstream.MatchUnmatched},
		{`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"text":"secret"}}}`, provstream.MatchSkipped},
		{`{"type":"assistant","parent_tool_use_id":"nested","message":{"content":[{"type":"text","text":"nested secret"}]}}`, provstream.MatchSkipped},
		{`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"secret"},{"type":"tool_use","id":"bad","name":"Bash","input":{"command":"oops"}}]}}`, provstream.MatchSkipped},
		{`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"bad-input","name":"Read"}]}}`, provstream.MatchSkipped},
		{`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"orphan","content":"secret"}]}}`, provstream.MatchSkipped},
	}
	for _, c := range cases {
		r := m.Map([]byte(c.line))
		if r.Kind != c.kind || len(r.Emissions) != 0 {
			t.Fatalf("classification %s: %+v", c.line, r)
		}
	}
	for _, name := range []string{"Read", "Glob", "Grep"} {
		r := m.Map([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"` + name + `","name":"` + name + `","input":{}}]}}`))
		if r.Kind != provstream.MatchOK || !r.PairOpened || len(r.Emissions) != 1 {
			t.Fatalf("known tool not admitted: %+v", r)
		}
		if r = m.Map([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"` + name + `","name":"` + name + `","input":{}}]}}`)); len(r.Emissions) != 0 {
			t.Fatal("duplicate pre")
		}
		r = m.Map([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + name + `","is_error":true,"content":[]}]}}`))
		if r.Kind != provstream.MatchOK || !r.PairClosed || r.Emissions[0].Data["output"].(map[string]interface{})["is_error"] != true {
			t.Fatalf("error result: %+v", r)
		}
	}
}

type fragmentReader struct {
	data []byte
	n    int
}

func (r *fragmentReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := r.n
	if n > len(p) {
		n = len(p)
	}
	if n > len(r.data) {
		n = len(r.data)
	}
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}
func TestWaveIClaudeGate_ChunkingAndNilCapture(t *testing.T) {
	raw := streamFixture(t)
	want := []byte("[" + strings.Join(strings.Split(strings.TrimSpace(string(raw)), "\n"), ",") + "]")
	for _, n := range []int{1, 2, 7, 4096} {
		rec := &telemetryRecorder{}
		tap := provstream.New(context.Background(), newTelemetryMapper(t.TempDir()), rec, "eng", "claude", provstream.StallConfig{})
		lines, mismatch, err := readGatedStream(&fragmentReader{data: append([]byte(nil), raw...), n: n}, expectedRosterTools, tap)
		tap.Close()
		if err != nil || mismatch != nil || !bytes.Equal(reassembleStreamJSON(lines), want) || len(rec.snapshot()) != 5 || tap.Coverage().PairsOpened != 1 || tap.Coverage().PairsClosed != 1 {
			t.Fatalf("chunk %d: err=%v mismatch=%v coverage=%+v", n, err, mismatch, tap.Coverage())
		}
		legacy, mm, e := readGatedStream(&fragmentReader{data: append([]byte(nil), raw...), n: n}, expectedRosterTools)
		if mm != nil || e != nil || !bytes.Equal(reassembleStreamJSON(legacy), want) {
			t.Fatalf("nil changed capture: %v %v", mm, e)
		}
	}
}

func TestWaveIClaudeGate_RejectsBeforeTelemetry(t *testing.T) {
	raw := string(streamFixture(t))
	for _, bad := range []string{strings.Replace(raw, `["Glob","Grep","Read"]`, `["Bash","Glob","Grep","Read"]`, 1), strings.Join(strings.Split(raw, "\n")[1:], "\n")} {
		rec := &telemetryRecorder{}
		tap := provstream.New(context.Background(), newTelemetryMapper(t.TempDir()), rec, "eng", "claude", provstream.StallConfig{})
		lines, mm, err := readGatedStream(strings.NewReader(bad), expectedRosterTools, tap)
		tap.Close()
		if err != nil || mm == nil || lines != nil || len(rec.snapshot()) != 0 || tap.Coverage().LinesSeen != 0 {
			t.Fatalf("gate leaked telemetry: %v %v %+v events=%+v", err, mm, tap.Coverage(), rec.snapshot())
		}
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
func requireShell(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("offline sh fixture unavailable: %v", err)
	}
}
func TestWaveIClaudeExec_StreamsBeforeExitAndPreservesCapture(t *testing.T) {
	requireShell(t)
	root := t.TempDir()
	release := filepath.Join(root, "release")
	exited := filepath.Join(root, "exited")
	lines := fixtureLines(t)
	prefix := string(bytes.Join(lines[:3], []byte("\n"))) + "\n"
	suffix := string(bytes.Join(lines[3:], []byte("\n"))) + "\n"
	script := "printf '%s' " + shellQuote(prefix) + "; while [ ! -e " + shellQuote(release) + " ]; do sleep 0.01; done; printf '%s' " + shellQuote(suffix) + "; printf diagnostic >&2; printf exited > " + shellQuote(exited)
	rec := &telemetryRecorder{release: release, exited: exited}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	tap := provstream.New(ctx, newTelemetryMapper(t.TempDir()), rec, "eng", "claude", provstream.StallConfig{})
	var stderr bytes.Buffer
	pid := 0
	out, err := (ExecRunner{}).RunWithTap(ctx, "sh", []string{"-c", script}, "", nil, &stderr, tap, func(p int) { pid = p })
	tap.Close()
	if err != nil || ctx.Err() != nil || pid <= 0 || stderr.String() != "diagnostic" || rec.premature || len(rec.snapshot()) != 5 {
		t.Fatalf("stream timing/capture: err=%v ctx=%v pid=%d stderr=%q premature=%v events=%d", err, ctx.Err(), pid, stderr.String(), rec.premature, len(rec.snapshot()))
	}
	legacyScript := "printf '%s' " + shellQuote(string(streamFixture(t))) + "; printf diagnostic >&2"
	var legacyErr bytes.Buffer
	legacy, e := (ExecRunner{}).Run(context.Background(), "sh", []string{"-c", legacyScript}, "", nil, &legacyErr, nil)
	if e != nil || !bytes.Equal(legacy, out) || legacyErr.String() != stderr.String() {
		t.Fatalf("legacy differed: %v", e)
	}
}

type streamingFixtureRunner struct {
	fakeRunner
	raw  []byte
	taps int
}

func (r *streamingFixtureRunner) RunWithTap(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, pid func(int)) ([]byte, error) {
	r.taps++
	r.gotArgs = args
	if pid != nil {
		pid(123)
	}
	tap.Started(123)
	lines, mm, err := readGatedStream(bytes.NewReader(r.raw), expectedRosterTools, tap)
	if mm != nil {
		return nil, mm
	}
	return reassembleStreamJSON(lines), err
}
func TestWaveIClaudeDriver_OptInInvokeResumeAndOff(t *testing.T) {
	raw := streamFixture(t)
	lines := fixtureLines(t)
	r := &streamingFixtureRunner{raw: raw, fakeRunner: fakeRunner{stdout: reassembleStreamJSON(lines)}}
	d := New(Config{Runner: r, BlobRoot: t.TempDir(), Getenv: func(string) string { return "0" }})
	e := testEngagement()
	before, err := d.Invoke(context.Background(), e, "first")
	if err != nil || before.Status != envelope.StatusSuccess || r.taps != 0 {
		t.Fatalf("default: %v %+v taps=%d", err, before, r.taps)
	}
	rec := &telemetryRecorder{}
	d.EnableTelemetry(rec)
	after, err := d.Invoke(context.Background(), e, "first")
	if err != nil || after.Status != before.Status || !reflect.DeepEqual(after.Model, before.Model) || !reflect.DeepEqual(after.Usage, before.Usage) || !reflect.DeepEqual(after.Response, before.Response) || !reflect.DeepEqual(after.Continuation, before.Continuation) || r.taps != 1 || len(rec.snapshot()) != 5 || d.TelemetryCoverage().LinesSeen != 6 {
		t.Fatalf("optin envelope or telemetry: %v %+v %+v coverage=%+v", err, before, after, d.TelemetryCoverage())
	}
	sid := "synthetic-session"
	e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &sid}
	e.Turn = 2
	resumed, err := d.Resume(context.Background(), e, "second")
	if err != nil || resumed.Status != envelope.StatusSuccess || r.taps != 2 || argValue(r.gotArgs, "--resume") != sid || resumed.Continuation.ID == nil || *resumed.Continuation.ID != sid || len(rec.snapshot()) != 10 {
		t.Fatalf("resume: %v %+v args=%v", err, resumed, r.gotArgs)
	}
	seenResumedUsage := false
	for _, emission := range rec.snapshot()[5:] {
		if emission.Type == pevent.TurnUsageObserved && emission.Data["turn"] != e.Turn {
			t.Fatalf("resumed usage turn = %#v, want %d", emission.Data["turn"], e.Turn)
		}
		seenResumedUsage = seenResumedUsage || emission.Type == pevent.TurnUsageObserved
	}
	if !seenResumedUsage {
		t.Fatalf("resumed telemetry has no turn_usage_observed event: %+v", rec.snapshot()[5:])
	}
	d.EnableTelemetry(nil)
	_, err = d.Invoke(context.Background(), e, "third")
	if err != nil || r.taps != 2 || d.TelemetryCoverage().LinesSeen != 0 || len(rec.snapshot()) != 10 {
		t.Fatalf("disable: %v taps=%d coverage=%+v", err, r.taps, d.TelemetryCoverage())
	}
	legacy := New(Config{Runner: &fakeRunner{stdout: reassembleStreamJSON(lines)}, BlobRoot: t.TempDir()})
	legacy.EnableTelemetry(rec)
	got, err := legacy.Invoke(context.Background(), testEngagement(), "legacy")
	if err != nil || got.Status != envelope.StatusSuccess || len(rec.snapshot()) != 10 || legacy.TelemetryCoverage().LinesSeen != 0 {
		t.Fatalf("legacy: %v %+v", err, got)
	}
}

func TestWaveIClaudeExec_FailurePathsKeepEvidence(t *testing.T) {
	requireShell(t)
	for _, badRoster := range []bool{false, true} {
		raw := string(streamFixture(t))
		if badRoster {
			raw = strings.Replace(raw, `["Glob","Grep","Read"]`, `["Bash"]`, 1)
		}
		script := "printf '%s' " + shellQuote(raw) + "; printf failure-diagnostic >&2; exit 7"
		rec := &telemetryRecorder{}
		tap := provstream.New(context.Background(), newTelemetryMapper(t.TempDir()), rec, "eng", "claude", provstream.StallConfig{})
		var stderr bytes.Buffer
		out, err := (ExecRunner{}).RunWithTap(context.Background(), "sh", []string{"-c", script}, "", nil, &stderr, tap, nil)
		tap.Close()
		if badRoster {
			var mismatch *RosterMismatchError
			if !errors.As(err, &mismatch) || out != nil || len(rec.snapshot()) != 0 {
				t.Fatalf("bad roster: %T %v events=%v", err, err, rec.snapshot())
			}
			continue
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 7 || stderr.String() != "failure-diagnostic" || len(rec.snapshot()) != 5 {
			t.Fatalf("failed process: %T %v stderr=%q", err, err, stderr.String())
		}
		var offErr bytes.Buffer
		off, legacyErr := (ExecRunner{}).Run(context.Background(), "sh", []string{"-c", script}, "", nil, &offErr, nil)
		if !errors.As(legacyErr, &exit) || exit.ExitCode() != 7 || !bytes.Equal(out, off) || stderr.String() != offErr.String() {
			t.Fatalf("off error evidence differs: %v", legacyErr)
		}
	}
}

func TestWaveIClaudeExec_StallClockRequiresAdmission(t *testing.T) {
	requireShell(t)
	first := string(fixtureLines(t)[0]) + "\n"
	for _, admitted := range []bool{false, true} {
		script := "sleep 0.08; printf '%s' " + shellQuote(strings.Replace(first, `["Glob","Grep","Read"]`, `["Bash"]`, 1))
		if admitted {
			script = "printf '%s' " + shellQuote(first) + "; sleep 0.08"
		}
		rec := &telemetryRecorder{}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		tap := provstream.New(ctx, newTelemetryMapper(t.TempDir()), rec, "eng", "claude", provstream.StallConfig{Timeout: 5 * time.Millisecond, CheckInterval: time.Millisecond})
		_, err := (ExecRunner{}).RunWithTap(ctx, "sh", []string{"-c", script}, "", nil, nil, tap, nil)
		tap.Close()
		cancel()
		silent := 0
		for _, em := range rec.snapshot() {
			if em.Type == pevent.TelemetrySilent {
				silent++
			}
		}
		if admitted {
			if err != nil || silent == 0 {
				t.Fatalf("admitted positive control: err=%v silence=%d", err, silent)
			}
		} else {
			if err == nil || silent != 0 || len(rec.snapshot()) != 0 {
				t.Fatalf("pre-init observation escaped gate: err=%v events=%v", err, rec.snapshot())
			}
		}
	}
}
