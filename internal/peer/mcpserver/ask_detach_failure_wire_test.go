package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDetachAskFailureWireCarriesReceiptThroughJSONRPC(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(`{"kind":"cli_error","budget":{"source":"admission","uncertain":false,"decision":{"mode":"enforced","limit":24,"window_seconds":3600,"count_before":2,"count_after":3,"admitted":true,"enforced":true,"unit":"admitted_ask_attempt","checked_at":"2026-12-11T23:00:00Z","effective_now":"2026-12-11T23:00:00Z","clock_clamped":false,"count_unit":"admitted_planned_provider_start","pool_scope":"workspace_initial_starts","charged_units":1}},"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","error":{"code":"worker_spawn_failed","message":"detached engagement could not start: boom"}}`), cliExit(5)
	})
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi","detach":true}}}`)
	if len(responses) != 1 {
		t.Fatalf("expected one JSON-RPC response line, got %d: %v", len(responses), responses)
	}
	result, ok := responses[0]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("response has no result object: %v", responses[0])
	}
	if result["isError"] != true {
		t.Fatalf("wire result must be isError:true, got %v", result)
	}
	content, ok := result["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("wire result must carry a text content block, got %v", result)
	}
	block, ok := content[0].(map[string]interface{})
	if !ok || !strings.Contains(block["text"].(string), "eng_01m6vq5rb8qv646cmt1g839myg") {
		t.Fatalf("wire text block dropped the engagement id: %v", content[0])
	}
	structured, ok := result["structuredContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("wire result must carry structuredContent, got %v", result)
	}
	raw, err := json.Marshal(structured)
	if err != nil {
		t.Fatalf("structuredContent did not round-trip through JSON: %v", err)
	}
	var reparsed map[string]interface{}
	if err := json.Unmarshal(raw, &reparsed); err != nil {
		t.Fatalf("structuredContent did not re-parse: %v", err)
	}
	if reparsed["delivery"] != "failed_after_admission" {
		t.Fatalf("wire structuredContent.delivery = %v", reparsed["delivery"])
	}
	if reparsed["engagement_id"] != "eng_01m6vq5rb8qv646cmt1g839myg" {
		t.Fatalf("wire structuredContent lost the engagement id: %v", reparsed)
	}
	if reparsed["code"] != "worker_spawn_failed" {
		t.Fatalf("wire structuredContent lost the error code: %v", reparsed)
	}
	if reparsed["budget_state"] != "recorded" {
		t.Fatalf("wire structuredContent lost budget_state: %v", reparsed)
	}
	recovery, _ := reparsed["recovery"].(string)
	if !strings.Contains(recovery, "peer_status") {
		t.Fatalf("wire structuredContent lost its safe recovery read: %v", reparsed)
	}
}
