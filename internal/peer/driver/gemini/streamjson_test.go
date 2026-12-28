package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestG2neg_NaiveSingleDecode_MisreadsStreamJSON_HistoricalBug(t *testing.T) {
	data := readFixture(t, "agy-stream-probe.jsonl")

	var env agyEnvelope
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(data)))
	perr := dec.Decode(&env)

	if perr != nil {
		t.Fatalf("naive single-value decode returned an error (%v) — the bug requires it to SUCCEED on the wrong frame", perr)
	}
	if env.Status == "SUCCESS" {
		t.Fatal("naive decode read Status=SUCCESS — the bug is that it reads the init line, whose Status is empty, not the terminal result")
	}
	wantConvID := "8174ebd3-e29e-4ca3-932d-5ba7c825993b"
	if env.ConversationID != wantConvID {
		t.Fatalf("naive decode ConversationID = %q, want %q (the init line's id) — pins that the decode succeeded on the WRONG frame, not that it failed outright", env.ConversationID, wantConvID)
	}
}

func TestG2_ParseStreamEnvelope_StreamShape(t *testing.T) {
	for _, fixture := range []string{"agy-stream-probe.jsonl", "agy-tool-probe.jsonl"} {
		t.Run(fixture, func(t *testing.T) {
			data := readFixture(t, fixture)
			env, err := parseStreamEnvelope(data)
			if err != nil {
				t.Fatalf("parseStreamEnvelope: %v", err)
			}
			if env.Status != "SUCCESS" || env.Response == "" || env.Usage.InputTokens == nil {
				t.Fatalf("parseStreamEnvelope returned a vacuous/incomplete envelope: %+v", env)
			}
		})
	}
}

func TestG2b_ParseStreamEnvelope_BlockingShape(t *testing.T) {
	blocking := []byte(`{"conversation_id":"conv-blocking-1","status":"SUCCESS","response":"pong","usage":{"input_tokens":10,"output_tokens":2}}`)
	env, err := parseStreamEnvelope(blocking)
	if err != nil {
		t.Fatalf("parseStreamEnvelope on blocking shape: %v", err)
	}
	if env.ConversationID != "conv-blocking-1" || env.Status != "SUCCESS" || env.Response != "pong" {
		t.Fatalf("parseStreamEnvelope misread the blocking shape: %+v", env)
	}
}

func TestG2_MultiResult_LastWins(t *testing.T) {
	stream := `{"event":"init","conversation_id":"c1"}
{"event":"result","result":{"conversation_id":"c1","status":"ERROR","response":"","error":"transient"}}
{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"final answer","usage":{"input_tokens":5}}}
`
	env, err := parseStreamEnvelope([]byte(stream))
	if err != nil {
		t.Fatalf("parseStreamEnvelope: %v", err)
	}
	if env.Status != "SUCCESS" || env.Response != "final answer" {
		t.Fatalf("parseStreamEnvelope did not take the LAST result frame: %+v", env)
	}
}

func TestG2_MutationCheck_FirstResultInsteadOfLast(t *testing.T) {
	stream := `{"event":"init","conversation_id":"c1"}
{"event":"result","result":{"conversation_id":"c1","status":"ERROR","response":"","error":"transient"}}
{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"final answer","usage":{"input_tokens":5}}}
`
	real, err := parseStreamEnvelope([]byte(stream))
	if err != nil {
		t.Fatalf("parseStreamEnvelope: %v", err)
	}
	firstWins := firstResultMutation([]byte(stream))
	if real.Status == firstWins.Status && real.Response == firstWins.Response {
		t.Fatal("mutation check failed to detect a difference between last-wins (correct) and first-wins (buggy) — TestG2_MultiResult_LastWins would not catch this mutation")
	}
	if firstWins.Status != "ERROR" {
		t.Fatalf("mutation helper itself is wrong: firstWins.Status = %q, want ERROR", firstWins.Status)
	}
}

func firstResultMutation(stdout []byte) agyEnvelope {
	for _, line := range bytesSplitLines(stdout) {
		var head struct {
			Event  string      `json:"event"`
			Result agyEnvelope `json:"result"`
		}
		if json.Unmarshal(line, &head) == nil && head.Event == "result" {
			return head.Result
		}
	}
	return agyEnvelope{}
}

func bytesSplitLines(b []byte) [][]byte {
	return bytes.Split(bytes.TrimSpace(b), []byte("\n"))
}

func TestOutputFormat_GatedByTelemetry(t *testing.T) {
	d := newTestDriver(Config{})
	if got := d.outputFormat(); got != "json" {
		t.Fatalf("outputFormat() before EnableTelemetry = %q, want %q", got, "json")
	}
	d.EnableTelemetry(noopEmitter{})
	if got := d.outputFormat(); got != "stream-json" {
		t.Fatalf("outputFormat() after EnableTelemetry = %q, want %q", got, "stream-json")
	}
}

type noopEmitter struct{}

func (noopEmitter) Emit(engagementID string, t pevent.EventType, data map[string]interface{}, metrics map[string]interface{}) error {
	return nil
}

func TestInvoke_StreamJSON_EndToEnd(t *testing.T) {
	root := t.TempDir()
	stream := readFixture(t, "agy-tool-probe.jsonl")
	runner := &fakeRunner{stdout: stream}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs")})
	d.EnableTelemetry(noopEmitter{})

	e := &driver.Engagement{EngagementID: "eng_stream_e2e", Seat: "gemini", ModelRequested: "gemini-3.6-flash-low", Turn: 1, OwnScratch: true}
	env, err := d.Invoke(context.Background(), e, "do a thing")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Status != "success" {
		t.Fatalf("env.Status = %q, want success — env: %+v", env.Status, env)
	}
	if got := argValue(runner.gotArgs, "--output-format"); got != "stream-json" {
		t.Fatalf("--output-format = %q, want stream-json once telemetry is enabled", got)
	}
}
