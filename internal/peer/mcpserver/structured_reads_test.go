package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func structuredOf(t *testing.T, response map[string]interface{}) map[string]interface{} {
	t.Helper()
	result, ok := response["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("no result object: %+v", response)
	}
	structured, ok := result["structuredContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("no structuredContent: %+v", result)
	}
	return structured
}

func TestTruncatedAskCarriesTheSignalInStructuredContent(t *testing.T) {
	blobText := strings.Repeat("A very long seat response. ", 20000)
	launcher := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version, Status: envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("test-model"), Usage: envelope.UnreportedUsage(),
	}}
	srv, stdout, _ := newTestServer(t, launcher)
	blobPath := filepath.Join(t.TempDir(), "response.txt")
	if err := os.WriteFile(blobPath, []byte(blobText), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher.invokeEnv.Response = &envelope.Response{SHA256: "deadbeef", Store: "test", BlobPath: blobPath, Bytes: int64(len(blobText))}
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"go"}}}`)
	got := structuredOf(t, responses[0])
	next, _ := got["next"].(map[string]interface{})
	hint, _ := got["hint"].(string)
	if got["truncated"] != true || next == nil {
		t.Fatalf("a paged answer must say truncated:true beside next; got truncated=%v next=%v", got["truncated"], next)
	}
	id, _ := got["engagement_id"].(string)
	digest, _ := next["expected_sha256"].(string)
	if !strings.Contains(hint, "RESPONSE TRUNCATED") || !strings.Contains(hint, "peer_result id "+id) || !strings.Contains(hint, digest) {
		t.Fatalf("hint must name the exact peer_result continuation: %q", hint)
	}
}

func TestCompleteAskCarriesNoTruncationFields(t *testing.T) {
	launcher := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version, Status: envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("test-model"), Usage: envelope.UnreportedUsage(),
	}}
	srv, stdout, _ := newTestServer(t, launcher)
	callAskBlocks(t, srv, stdout, launcher, "short")
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"again"}}}`)
	got := structuredOf(t, responses[0])
	if _, has := got["truncated"]; has {
		t.Fatalf("a complete answer must not carry truncated: %+v", got)
	}
	if _, has := got["hint"]; has {
		t.Fatalf("a complete answer must not carry hint: %+v", got)
	}
}
