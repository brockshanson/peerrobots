package mcpserver

import (
	"strings"
	"testing"
)

func TestToolsListAdvertisesIdempotencyKey(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	result := responses[1]["result"].(map[string]interface{})
	tools := result["tools"].([]interface{})
	first := tools[0].(map[string]interface{})
	if first["name"] != "peer_ask" {
		t.Fatalf("expected first tool peer_ask, got %v", first["name"])
	}
	schema := first["inputSchema"].(map[string]interface{})
	props := schema["properties"].(map[string]interface{})
	idem, ok := props["idempotency_key"].(map[string]interface{})
	if !ok {
		t.Fatalf("peer_ask inputSchema lacks idempotency_key: %#v", props)
	}
	if idem["type"] != "string" {
		t.Errorf("idempotency_key type = %v, want string", idem["type"])
	}
	if maxLen, _ := idem["maxLength"].(float64); int(maxLen) != maxIdempotencyKeyBytes {
		t.Errorf("idempotency_key maxLength = %v, want %d", idem["maxLength"], maxIdempotencyKeyBytes)
	}
	required, _ := schema["required"].([]interface{})
	for _, r := range required {
		if r == "idempotency_key" {
			t.Fatalf("idempotency_key must stay optional: required=%v", required)
		}
	}
}

func TestPeerAskForwardsIdempotencyKeyToCLI(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(detachedObject), nil
	})
	runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"go","idempotency_key":"abc-123","detach":true}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"go","detach":true}}}`,
	)
	if len(*calls) != 2 {
		t.Fatalf("RunCLI calls = %d, want 2: %#v", len(*calls), *calls)
	}
	keyed, unkeyed := (*calls)[0], (*calls)[1]
	if !hasFlagValue(keyed, "--idempotency-key", "abc-123") {
		t.Fatalf("keyed call argv lacks --idempotency-key abc-123: %v", keyed)
	}
	for _, arg := range unkeyed {
		if arg == "--idempotency-key" {
			t.Fatalf("unkeyed call argv carries --idempotency-key: %v", unkeyed)
		}
	}
}

func hasFlagValue(argv []string, flag, value string) bool {
	for i, a := range argv {
		if a == flag && i+1 < len(argv) && argv[i+1] == value {
			return true
		}
	}
	return false
}

func TestPeerAskRefusesOversizedIdempotencyKeyWithoutCallingCLI(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(detachedObject), nil
	})
	oversized := strings.Repeat("k", maxIdempotencyKeyBytes+1)
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"go","detach":true,"idempotency_key":"`+oversized+`"}}}`,
	)
	result := responses[0]["result"].(map[string]interface{})
	if isErr, _ := result["isError"].(bool); !isErr {
		t.Fatalf("oversized idempotency_key was not refused: %#v", result)
	}
	if len(*calls) != 0 {
		t.Fatalf("refusal still called the CLI: %#v", *calls)
	}
}
