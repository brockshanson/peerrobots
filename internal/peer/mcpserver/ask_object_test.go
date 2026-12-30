package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
)

const (
	codexReceiptAnswerer = "OpenAI Codex; account: unknown; plan: unknown"
	codexRecordLocation  = "This chat (if any), plus a local copy on this computer."
	codexAllowance       = "Codex limits or API usage; not your ChatGPT chat allowance."
)

func TestAskStructuredContentIsTheAskJSONObject(t *testing.T) {
	launcher := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("test-model"),
		Usage:           envelope.UnreportedUsage(),
	}}
	srv, stdout, _ := newTestServer(t, launcher)
	blobPath := filepath.Join(t.TempDir(), "response.txt")
	if err := os.WriteFile(blobPath, []byte("a structured answer"), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher.invokeEnv.Response = &envelope.Response{SHA256: "deadbeef", Store: "test", BlobPath: blobPath, Bytes: 19}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"go"}}}`)
	result := responses[0]["result"].(map[string]interface{})
	structured, ok := result["structuredContent"].(map[string]interface{})
	if !ok || result["isError"] == true {
		t.Fatalf("ask result = %v", result)
	}
	for _, key := range []string{"engagement_id", "turn", "seat", "status", "response_text", "digest_verified", "receipt", "budget", "trust", "warnings", "page", "retrieval_uri"} {
		if _, present := structured[key]; !present {
			t.Errorf("ask object lacks %q: %v", key, structured)
		}
	}
	if structured["trust"] != "provider_authored" || structured["digest_verified"] != true {
		t.Fatalf("ask object does not attest a verified provider answer: %v", structured)
	}
	assertStructuredReceipt(t, structured)
	if budget, _ := structured["budget"].(map[string]interface{}); budget == nil || budget["source"] != "admission" {
		t.Fatalf("ask object omits its top-level admission custody: %v", structured)
	}
}

func assertStructuredReceipt(t *testing.T, structured map[string]interface{}) {
	t.Helper()
	receipt, ok := structured["receipt"].(map[string]interface{})
	if !ok {
		t.Fatalf("structured result lacks receipt: %v", structured)
	}
	for key, want := range map[string]string{
		"answerer":        codexReceiptAnswerer,
		"record_location": codexRecordLocation,
		"allowance":       codexAllowance,
	} {
		if got := receipt[key]; got != want {
			t.Fatalf("structured receipt %s = %q, want %q", key, got, want)
		}
	}
}

func TestReadAndSteerStructuredContentEqualsCLIJSON(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		switch args[0] {
		case "result":
			return []byte(presentationResultJSON), nil, nil
		case "nudge":
			return presentationResultJSONForSeat(t, "claude"), nil, nil
		default:
			t.Fatalf("unexpected CLI invocation: %q", args)
			return nil, nil, nil
		}
	}
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_0123456789abcdefghjkmnpqr"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"peer_steer","arguments":{"id":"eng_0123456789abcdefghjkmnpqr","message":"retry"}}}`,
	)
	want := []map[string]interface{}{
		decodePresentationJSON(t, presentationResultJSON),
		decodePresentationJSON(t, string(presentationResultJSONForSeat(t, "claude"))),
	}
	for i, response := range responses {
		structured := structuredContent(t, responseResult(t, response))
		if !reflect.DeepEqual(structured, want[i]) {
			t.Fatalf("MCP structuredContent differs from matching CLI object:\n mcp=%#v\n cli=%#v", structured, want[i])
		}
		for _, key := range []string{"budget", "admission"} {
			if got, present := structured[key]; !present || got == nil {
				t.Fatalf("MCP structuredContent lost CLI %s: %v", key, structured)
			}
		}
	}
}

func presentationResultJSONForSeat(t *testing.T, seat string) []byte {
	t.Helper()
	value := decodePresentationJSON(t, presentationResultJSON)
	value["seat"] = seat
	receipt := resultjson.ReceiptForSeat(seat)
	value["receipt"] = map[string]string{
		"answerer": receipt.Answerer, "record_location": receipt.RecordLocation, "allowance": receipt.Allowance,
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestMetadataOnlyNoCaptureReceiptNamesNoAnswerer(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if args[0] != "result" {
			t.Fatalf("unexpected CLI invocation: %q", args)
		}
		return []byte(`{"engagement_id":"eng_0123456789abcdefghjkmnpqr","turn":4,"seat":"codex","status":"timeout","response_text":null,"receipt":{"answerer":"No answer was captured.","record_location":"No provider answer record was captured.","allowance":"No provider allowance can be attributed to an answer."}}`), nil, nil
	}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_0123456789abcdefghjkmnpqr","metadata_only":true}}}`)
	result := responseResult(t, responses[0])
	text := contentText(t, result)
	wantText := "No answer was captured (status: timeout). Inspect with peer_status id eng_0123456789abcdefghjkmnpqr."
	if text != wantText {
		t.Fatalf("metadata-only no-capture text = %q, want %q", text, wantText)
	}
	receipt := structuredContent(t, result)["receipt"].(map[string]interface{})
	if receipt["answerer"] != resultjson.NoAnswerCaptured {
		t.Fatalf("uncaptured turn receipt names a provider: %v", receipt)
	}
}

func TestMetadataOnlyUnopenedAnswerNamesRecordedAnswer(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if args[0] != "result" {
			t.Fatalf("unexpected CLI invocation: %q", args)
		}
		return []byte(`{"engagement_id":"eng_0123456789abcdefghjkmnpqr","turn":4,"seat":"codex","status":"success","response":{"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","store":"agents-blobs","blob_path":"<local-blob-path>","bytes":14},"digest_verified":null,"response_text":null,"receipt":{"answerer":"OpenAI Codex; account: unknown; plan: unknown","record_location":"This chat (if any), plus a local copy on this computer.","allowance":"Codex limits or API usage; not your ChatGPT chat allowance."}}`), nil, nil
	}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_0123456789abcdefghjkmnpqr","metadata_only":true}}}`)
	text := contentText(t, responseResult(t, responses[0]))
	want := "Metadata only; an answer is recorded (not opened). Read it with peer_result id eng_0123456789abcdefghjkmnpqr turn 4."
	if text != want {
		t.Fatalf("metadata-only unopened answer text = %q, want %q", text, want)
	}
}

func TestMetadataOnlyUnverifiedDigestDoesNotClaimStoredAnswer(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if args[0] != "result" {
			t.Fatalf("unexpected CLI invocation: %q", args)
		}
		return []byte(`{"engagement_id":"eng_0123456789abcdefghjkmnpqr","turn":4,"seat":"codex","status":"success","digest_verified":false,"response_text":null,"receipt":{"answerer":"OpenAI Codex; account: unknown; plan: unknown","record_location":"This chat (if any), plus a local copy on this computer.","allowance":"Codex limits or API usage; not your ChatGPT chat allowance."}}`), nil, nil
	}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_0123456789abcdefghjkmnpqr","metadata_only":true}}}`)
	text := contentText(t, responseResult(t, responses[0]))
	want := "No verified answer text (status: success, digest not verified). Inspect with peer_status id eng_0123456789abcdefghjkmnpqr turn 4."
	if text != want {
		t.Fatalf("metadata-only unverified text = %q, want %q", text, want)
	}
	if strings.Contains(text, "answer is stored") {
		t.Fatalf("unverified metadata claims a stored answer: %q", text)
	}
}

func TestMetadataOnlyRefusedEngagementReturnsRecordedFacts(t *testing.T) {
	launcher := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusRefused,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("test-model"),
		Usage:           envelope.UnreportedUsage(),
		Error:           &envelope.Error{Code: "provider_refusal", Message: "fixture provider refusal"},
	}}
	srv, stdout, _ := newTestServer(t, launcher)
	data, _, askErr := emulateAsk(context.Background(), srv, emulatedState(t, srv).deps, []string{"codex", "--timeout", "30s", "--json", "--", "fixture refusal"})
	if exitCode(askErr) != emuExitRefused {
		t.Fatalf("fixture ask exit=%v stdout=%s", askErr, data)
	}
	var recorded map[string]interface{}
	if err := json.Unmarshal(data, &recorded); err != nil {
		t.Fatal(err)
	}
	id, _ := recorded["engagement_id"].(string)
	if id == "" {
		t.Fatalf("fixture refusal omitted engagement id: %s", data)
	}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"`+id+`","metadata_only":true}}}`)
	result := responseResult(t, responses[0])
	structured := structuredContent(t, result)
	if structured["status"] != "refused" || result["isError"] == true {
		t.Fatalf("metadata-only refusal was not a normal recorded result: %#v", result)
	}
	errorObject, ok := structured["error"].(map[string]interface{})
	if !ok || errorObject["code"] != "provider_refusal" {
		t.Fatalf("metadata-only refusal lost recorded facts: %#v", structured)
	}
}

func TestMetadataOnlyFailedTurnReturnsRecordedFacts(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if args[0] != "result" || !hasArg(args, "--metadata-only") {
			t.Fatalf("metadata-only result argv = %q", args)
		}
		return []byte(`{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","status":"error","error":{"code":"provider_failed","message":"fixture provider failure"}}`), nil, cliExit(emuExitProviderFailed)
	}

	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_01m6vq5rb8qv646cmt1g839myg","metadata_only":true}}}`)
	result := responseResult(t, responses[0])
	if result["isError"] == true {
		t.Fatalf("metadata-only failed turn was a tool error: %#v", result)
	}
	structured := structuredContent(t, result)
	if structured["status"] != "error" {
		t.Fatalf("metadata-only failed turn lost its status: %#v", structured)
	}
	errorObject, ok := structured["error"].(map[string]interface{})
	if !ok || errorObject["code"] != "provider_failed" || errorObject["message"] != "fixture provider failure" {
		t.Fatalf("metadata-only failed turn lost recorded error facts: %#v", structured)
	}
}

func TestMetadataOnlyCLIErrorRemainsAToolError(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		exit         cliExit
	}{
		{"other exit", "refused", cliExit(99)},
		{"not failed", "timeout", emuExitProviderFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
			srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
				return []byte(`{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","status":"` + tc.status + `","error":{"code":"result_unavailable","message":"fixture CLI failure"}}`), nil, tc.exit
			}
			res := callTool(t, srv, "peer_result", `{"id":"eng_01m6vq5rb8qv646cmt1g839myg","metadata_only":true}`)
			if !res.IsError || !strings.Contains(res.Content[0].Text, "fixture CLI failure") {
				t.Fatalf("non-recorded CLI error was presented as metadata: %+v", res)
			}
		})
	}
}

func TestResultWithMissingReceiptUsesSeatFallbackInReadableText(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	legacy := decodePresentationJSON(t, presentationResultJSON)
	delete(legacy, "receipt")
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if args[0] != "result" {
			t.Fatalf("unexpected CLI invocation: %q", args)
		}
		return raw, nil, nil
	}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_0123456789abcdefghjkmnpqr"}}}`)
	text := contentText(t, responseResult(t, responses[0]))
	want := providerAnswerPrefix + presentationAnswer + "\n\n" + answerReceipt(resultjson.ReceiptForSeat("codex"), observedModelFromStructured(legacy), "eng_0123456789abcdefghjkmnpqr", 0, receiptFactsFromStructured(legacy))
	if text != want {
		t.Fatalf("legacy receipt fallback text = %q, want %q", text, want)
	}
}

func TestCaptureFailureDoesNotBypassTheDigest(t *testing.T) {
	for _, code := range []int{0, emuExitProviderFailed} {
		srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
			var err error
			if code != 0 {
				err = cliExit(code)
			}
			return []byte(`{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","turn":1,"status":"error","error":{"code":"worktree_capture_failed"},"response_text":"unverified body","digest_verified":false}`), nil, err
		}
		responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_01m6vq5rb8qv646cmt1g839myg"}}}`)
		result, ok := responses[0]["result"].(map[string]interface{})
		if !ok {
			t.Fatalf("missing tool result: %v", responses[0])
		}
		raw, _ := json.Marshal(result)
		if result["isError"] != true || result["structuredContent"] != nil || strings.Contains(string(raw), "unverified body") {
			t.Fatalf("exposed a failed verification, exit %d: %s", code, raw)
		}
	}
}

func TestCaptureFailureKeepsTheVerifiedAnswer(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		return []byte(`{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","seat":"codex","turn":1,"status":"error","trust":"provider_authored","error":{"code":"worktree_capture_failed"},"response_text":"the saved report","digest_verified":true,"warnings":[],"model":{},"receipt":{"answerer":"a","record_location":"b","allowance":"c"}}`), nil, cliExit(emuExitProviderFailed)
	}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_01m6vq5rb8qv646cmt1g839myg"}}}`)
	result, _ := responses[0]["result"].(map[string]interface{})
	raw, _ := json.Marshal(result)
	if result["isError"] != true || !strings.Contains(string(raw), "the saved report") || !strings.Contains(string(raw), "The files weren't saved") {
		t.Fatalf("failed hire lost its answer or its failure: %s", raw)
	}
}
