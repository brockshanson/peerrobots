package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

const presentationAnswer = "The seat's readable answer."

var providerAnswerPrefix = trustLabel(resultread.TrustProviderAuthored) + "\n\n"

const presentationResultJSON = `{
  "engagement_id":"eng_0123456789abcdefghjkmnpqr",
  "turn":0,
  "seat":"codex",
  "verb":"ask",
  "state":"idle",
  "status":"success",
  "model":{"requested":"gpt-5.6-sol","observed":"gpt-5.6-sol","verification":"observed"},
  "usage":{"availability":"unreported","input":null,"output":null,"thinking":null,"cache_read":null,"cache_write":null,"cost_micros":null},
  "response":{"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","store":"peerrobots-blobs","blob_path":"/private/state/blobs/sha256/answer.raw","bytes":27},
  "digest_verified":true,
  "trust":"provider_authored",
  "response_text":"The seat's readable answer.",
  "harvested_at":null,
  "admission":{"plan_id":"eng_0123456789abcdefghjkmnpqr","role":"parent","member_index":null,"charged_units":1,"grant_version":2},
  "budget":{"source":"admission","uncertain":false,"ticket":{"count_before":0,"count_after":1,"engagement_id":"eng_0123456789abcdefghjkmnpqr","admitted_at":"2026-11-07T00:00:00Z","kind":"ask","units":1},"count_unit":"admitted_planned_provider_start","pool_scope":"workspace_initial_starts","charged_units":1},
  "receipt":{"answerer":"OpenAI Codex; account: unknown; plan: unknown","record_location":"This chat (if any), plus a local copy on this computer.","allowance":"Codex limits or API usage; not your ChatGPT chat allowance."}
}`

const presentationStatusJSON = `{
  "rows":[],
  "event_parse_errors":0,
  "event_log_missing":false,
  "event_fields_rejected":0,
  "harvested_hidden":0,
  "status_version":"v1:abc123",
  "freshness":{"checked_at":"2026-10-18T22:54:00Z","next_check_after_seconds":0}
}`

func decodePresentationJSON(t *testing.T, raw string) map[string]interface{} {
	t.Helper()
	var got map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return got
}

func responseResult(t *testing.T, response map[string]interface{}) map[string]interface{} {
	t.Helper()
	result, ok := response["result"].(map[string]interface{})
	if !ok || result["isError"] == true {
		t.Fatalf("tool result = %#v, want successful tool result", response)
	}
	return result
}

func contentText(t *testing.T, result map[string]interface{}) string {
	t.Helper()
	blocks, ok := result["content"].([]interface{})
	if !ok || len(blocks) < 1 {
		t.Fatalf("content = %#v, want one readable text block", result["content"])
	}
	for _, extra := range blocks[1:] {
		if b, _ := extra.(map[string]interface{}); b["type"] != "resource_link" {
			t.Fatalf("content = %#v, want one readable text block then only resource_links", result["content"])
		}
	}
	block, ok := blocks[0].(map[string]interface{})
	if !ok || block["type"] != "text" {
		t.Fatalf("content block = %#v, want text", blocks[0])
	}
	text, ok := block["text"].(string)
	if !ok {
		t.Fatalf("content text = %#v", block["text"])
	}
	return text
}

func structuredContent(t *testing.T, result map[string]interface{}) map[string]interface{} {
	t.Helper()
	got, ok := result["structuredContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("structuredContent = %#v, want object", result["structuredContent"])
	}
	return got
}

func TestToolResultsAreReadableAndStructured(t *testing.T) {
	answerPath := filepath.Join(t.TempDir(), "response.txt")
	writeFile(t, answerPath, presentationAnswer)
	observed := "gpt-5.6-sol"
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Seat:            "codex",
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model: envelope.Model{
				Requested: observed, Observed: &observed, Verification: envelope.Observed,
			},
			Usage: envelope.UnreportedUsage(),
			Response: &envelope.Response{
				SHA256: "deadbeef", Store: "test", BlobPath: answerPath, Bytes: int64(len(presentationAnswer)),
			},
		},
	}
	srv, stdout, _ := newTestServer(t, launcher)
	deps := &emulatedState(t, srv).deps
	resolve := deps.ResolveLauncher
	deps.ResolveLauncher = func(seat, model, effort string, getenv func(string) string, w io.Writer) (driver.Launcher, string, string, error) {
		fmt.Fprintln(w, "internal note sample0142 must not reach tool text")
		return resolve(seat, model, effort, getenv, w)
	}
	emulated := srv.cfg.RunCLI
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		switch args[0] {
		case "ask":
			return emulated(ctx, args)
		case "status":
			return []byte(presentationStatusJSON), nil, nil
		case "result":
			if len(args) > 2 && args[2] != "eng_0123456789abcdefghjkmnpqr" {
				return emulated(ctx, args)
			}
			return []byte(presentationResultJSON), nil, nil
		default:
			t.Fatalf("unexpected CLI re-exec: %q", args)
			return nil, nil, nil
		}
	}

	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"offline fixture"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"peer_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_0123456789abcdefghjkmnpqr"}}}`,
	)
	if len(responses) != 3 {
		t.Fatalf("responses=%#v, want three", responses)
	}

	ask := responseResult(t, responses[0])
	askText := contentText(t, ask)
	if !strings.HasPrefix(askText, providerAnswerPrefix+presentationAnswer+"\n\nAnswered by: ") {
		t.Fatalf("peer_ask must lead with the trust label, then the seat answer, then its short receipt, got %q", askText)
	}
	askData := structuredContent(t, ask)
	if askData["response_text"] != presentationAnswer || askData["seat"] != "codex" {
		t.Fatalf("peer_ask structured data lost its CLI result fields: %#v", askData)
	}
	blobPath, _ := askData["response"].(map[string]interface{})["blob_path"].(string)
	if !filepath.IsAbs(blobPath) {
		t.Fatalf("peer_ask structured data lost its reachable absolute blob path: %q", blobPath)
	}
	if strings.Contains(askText, blobPath) || strings.Contains(askText, "sample0142") {
		t.Fatalf("peer_ask text leaked internal metadata: %q", askText)
	}
	assertAnswerReceipt(t, askText, askData)

	status := responseResult(t, responses[1])
	statusText := contentText(t, status)
	statusData := structuredContent(t, status)
	var statusTextData map[string]interface{}
	if err := json.Unmarshal([]byte(statusText), &statusTextData); err != nil {
		t.Fatalf("peer_status text is not its readable JSON snapshot: %v\n%s", err, statusText)
	}
	if !reflect.DeepEqual(statusTextData, statusData) {
		t.Fatalf("peer_status text and structuredContent disagree:\ntext=%#v\nstructured=%#v", statusTextData, statusData)
	}

	result := responseResult(t, responses[2])
	resultText := contentText(t, result)
	if !strings.HasPrefix(resultText, providerAnswerPrefix+presentationAnswer+"\n\nAnswered by: ") {
		t.Fatalf("peer_result must lead with the trust label, then the seat answer, then its short receipt, got %q", resultText)
	}
	if strings.Contains(resultText, "/private/state") || strings.Contains(resultText, "sample0142") {
		t.Fatalf("peer_result text leaked internal metadata: %q", resultText)
	}
	resultData := structuredContent(t, result)
	assertStructuredReceipt(t, resultData)
	if !reflect.DeepEqual(resultData, decodePresentationJSON(t, presentationResultJSON)) {
		t.Fatalf("peer_result structuredContent diverged from CLI --json:\n got=%#v\nwant=%#v", resultData, decodePresentationJSON(t, presentationResultJSON))
	}
	assertAnswerReceipt(t, resultText, resultData)
}

func assertAnswerReceipt(t *testing.T, text string, data map[string]interface{}) {
	t.Helper()
	_, ok := data["turn"].(float64)
	if !ok {
		t.Fatalf("missing turn from structuredContent: %#v", data)
	}
	head := fmt.Sprintf("Answered by: %s\nModel: %s · ", codexReceiptAnswerer, observedModelFromStructured(data))
	tail := fmt.Sprintf("Record: %s Allowance: %s\nNext: to read it again, call peer_result with id %s.", codexRecordLocation, codexAllowance, data["engagement_id"])
	if !strings.Contains(text, head) || !strings.Contains(text, tail) {
		t.Fatalf("receipt=%q, want lines starting %q and containing %q", text, head, tail)
	}
	for _, label := range []string{"Elapsed: ", "Cost: ", "Fence: ", "Answer file: "} {
		if !strings.Contains(text, label) {
			t.Fatalf("receipt=%q lacks %q", text, label)
		}
	}
	if strings.Contains(text, "engagement ") {
		t.Fatalf("receipt leaks implementation jargon: %q", text)
	}
}

func TestToolContractsDeclareOutputSchemasAndAnnotations(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools := responses[0]["result"].(map[string]interface{})["tools"].([]interface{})
	wantRefs := map[string]string{
		"peer_ask":    "https://peerrobots/schemas/peer-ask-output.v1.json",
		"peer_status": "https://peerrobots/schemas/peer-status.v1.json",
		"peer_result": "https://peerrobots/schemas/peer-ask-output.v1.json",
		"peer_steer":  "https://peerrobots/schemas/peer-result.v1.json",
		"peer_judge":  "https://peerrobots/schemas/peer-judge-output.v1.json",
		"peer_doctor": "https://peerrobots/schemas/doctor.v1.json",
	}
	for _, raw := range tools {
		tool := raw.(map[string]interface{})
		name := tool["name"].(string)
		wantRef, tracked := wantRefs[name]
		if !tracked {
			continue
		}
		schema, ok := tool["outputSchema"].(map[string]interface{})
		if !ok || schema["type"] != "object" {
			t.Fatalf("%s outputSchema=%#v, want a declared object schema", name, tool["outputSchema"])
		}
		refs := schema["allOf"]
		if name == peerResultTool.Name {
			refs = schema["anyOf"]
		}
		list, ok := refs.([]interface{})
		if !ok || len(list) < 1 || list[0].(map[string]interface{})["$ref"] != wantRef {
			t.Fatalf("%s outputSchema must refer to its CLI JSON schema, got %#v", name, schema)
		}
		if name == peerResultTool.Name && (len(list) != 3 || list[1].(map[string]interface{})["$ref"] != peerOverviewOutputSchemaRef || list[2].(map[string]interface{})["$ref"] != peerFindingsOutputSchemaRef) {
			t.Fatalf("peer_result outputSchema must also admit metadata overview and findings.v1, got %#v", list)
		}
		if name == peerAskTool.Name || name == peerResultTool.Name || name == peerSteerTool.Name {
			defs := schema["$defs"].(map[string]interface{})
			properties := defs["peer-result.v1"].(map[string]interface{})["properties"].(map[string]interface{})
			if _, present := properties["receipt"]; !present {
				t.Fatalf("%s MCP output schema omits receipt", name)
			}
		}
		annotations := tool["annotations"].(map[string]interface{})
		engages := name == "peer_ask" || name == "peer_steer" || name == "peer_judge"
		if annotations["readOnlyHint"] != !engages || annotations["openWorldHint"] != engages {
			t.Fatalf("%s annotations=%#v", name, annotations)
		}
	}
}

func TestOlderProtocolStillGetsFullReadableResultText(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if !reflect.DeepEqual(args, []string{"result", "--json", "eng_0123456789abcdefghjkmnpqr", "--max-bytes", strconv.Itoa(srv.resultPageBytes())}) {
			t.Fatalf("CLI args=%q", args)
		}
		return []byte(presentationResultJSON), nil, nil
	}
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_0123456789abcdefghjkmnpqr"}}}`,
	)
	if got := responses[0]["result"].(map[string]interface{})["protocolVersion"]; got != versionLegacy {
		t.Fatalf("legacy initialize negotiated %q", got)
	}
	text := contentText(t, responseResult(t, responses[1]))
	if !strings.HasPrefix(text, providerAnswerPrefix+presentationAnswer) || !strings.Contains(text, "Answered by: "+codexReceiptAnswerer) || !strings.Contains(text, "call peer_result with id eng_0123456789abcdefghjkmnpqr.") {
		t.Fatalf("legacy client lost the readable answer: %q", text)
	}
}

func TestToolErrorsStartWithAnActionableSummary(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		return nil, []byte("internal note sample0142"), fmt.Errorf("exit status 5")
	}
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":"eng_missing"}}}`)
	result := responses[0]["result"].(map[string]interface{})
	if result["isError"] != true {
		t.Fatalf("failure must be a tool error: %#v", result)
	}
	if text := contentText(t, result); !strings.HasPrefix(text, "peer_result:") {
		t.Fatalf("error must start with its actionable tool summary, got %q", text)
	}
}
