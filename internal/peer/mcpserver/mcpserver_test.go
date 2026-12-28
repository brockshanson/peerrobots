package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

type fakeLauncher struct {
	seat      driver.SeatID
	fenceErr  error
	fenceCeil fence.Profile
	invokeEnv *envelope.Envelope
	invokeErr error
}

func TestConfigHasNoTestOnlyAskDependencies(t *testing.T) {
	configType := reflect.TypeOf(Config{})
	for _, field := range []string{"AskDeps", "AskDepsFor"} {
		if _, present := configType.FieldByName(field); present {
			t.Fatalf("mcpserver.Config exposes test-only %s", field)
		}
	}
}

func (f *fakeLauncher) Seat() driver.SeatID { return f.seat }
func (f *fakeLauncher) Tier() driver.Tier   { return driver.TierProcess }
func (f *fakeLauncher) Capture(context.Context, io.Reader, *driver.Engagement) (*envelope.Envelope, error) {
	return nil, nil
}
func (f *fakeLauncher) Fence(req fence.Request) (fence.Profile, error) {
	if f.fenceErr != nil {
		return f.fenceCeil, f.fenceErr
	}
	granted := make(fence.Profile, len(fence.AllSlats))
	for _, s := range fence.AllSlats {
		enforcement := fence.Honor
		if s == fence.SlatFS {
			enforcement = fence.Enforced
		}
		granted[s] = fence.SlatProfile{Mode: req[s], Enforcement: enforcement}
	}
	return granted, nil
}
func (f *fakeLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if f.invokeEnv != nil {
		env := *f.invokeEnv
		env.EngagementID = e.EngagementID
		env.Turn = e.Turn
		if env.Seat == "" {
			env.Seat = string(f.seat)
		}
		// engage.Ask reads the assigned artifact — e.Workdir/e.EngagementID
		// +".result" — before trusting a success envelope; a fake seat
		// that never writes it fails loudly (harvest_output_missing), same
		// as engage's own fakeLauncher (internal/peer/engage/ask_test.go).
		if env.Status == envelope.StatusSuccess && e.Workdir != nil && *e.Workdir != "" {
			content := []byte("fake artifact")
			if env.Response != nil && env.Response.BlobPath != "" {
				if data, rerr := os.ReadFile(env.Response.BlobPath); rerr == nil {
					content = data
				}
			}
			path := filepath.Join(*e.Workdir, e.EngagementID+".result")
			if err := os.WriteFile(path, content, 0o644); err != nil {
				return nil, err
			}
		}
		return &env, f.invokeErr
	}
	return nil, f.invokeErr
}
func (f *fakeLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	return nil, nil
}

func newTestServer(t *testing.T, launcher driver.Launcher) (*Server, *bytes.Buffer, *bytes.Buffer) {
	srv, stdout, stderr, _ := newTestServerWithRoot(t, launcher)
	return srv, stdout, stderr
}

func fakeNormalizeSeatAlias(seat string) string {
	if seat == "claude-consult" {
		return "claude"
	}
	return seat
}

func newTestServerWithRoot(t *testing.T, launcher driver.Launcher) (*Server, *bytes.Buffer, *bytes.Buffer, string) {
	t.Helper()
	root := t.TempDir()
	var stdout, stderr bytes.Buffer
	srv := New(Config{
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: func(string) string { return "" },
	})
	installEmulatedCLI(t, srv, AskDeps{
		ResolveLauncher: func(seat string, explicitModel string, explicitEffort string, getenv func(string) string, w io.Writer) (driver.Launcher, string, string, error) {
			resolved := launcher
			if fl, ok := launcher.(*fakeLauncher); ok {
				clone := *fl
				clone.seat = driver.SeatID(fakeNormalizeSeatAlias(seat))
				resolved = &clone
			}
			if explicitModel != "" {
				return resolved, explicitModel, explicitEffort, nil
			}
			return resolved, "test-model", explicitEffort, nil
		},
		RegistryRoot: filepath.Join(root, "registry"),
		BlobRoot:     filepath.Join(root, "blobs"),
		EnvelopeRoot: filepath.Join(root, "envelopes"),
		ScratchRoot:  filepath.Join(root, "scratch"),
		LogDir:       filepath.Join(root, "events"),
		SessionID:    "test-session",
		RunID:        "test-run",
	})
	srv.cfg.RunCLI = emulatedCLI(srv)
	return srv, &stdout, &stderr, root
}

func runLines(t *testing.T, srv *Server, stdout *bytes.Buffer, lines ...string) []map[string]interface{} {
	t.Helper()
	ctx := context.Background()
	for _, line := range lines {
		srv.handleLine(ctx, line)
	}
	var out []map[string]interface{}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		txt := strings.TrimSpace(scanner.Text())
		if txt == "" {
			continue
		}
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(txt), &m); err != nil {
			t.Fatalf("decode response line %q: %v", txt, err)
		}
		out = append(out, m)
	}
	return out
}

func TestToolsListShape(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	if len(responses) != 2 {
		t.Fatalf("expected 2 responses, got %d: %+v", len(responses), responses)
	}
	listResp := responses[1]
	if _, hasErr := listResp["error"]; hasErr {
		t.Fatalf("tools/list returned an error: %+v", listResp)
	}
	result, ok := listResp["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("tools/list result not an object: %+v", listResp)
	}
	tools, ok := result["tools"].([]interface{})
	if !ok || len(tools) == 0 {
		t.Fatalf("tools/list returned no tools: %+v", result)
	}
	first, ok := tools[0].(map[string]interface{})
	if !ok {
		t.Fatalf("tool entry not an object: %+v", tools[0])
	}
	if first["name"] != "peer_ask" {
		t.Fatalf("expected first tool peer_ask, got %v", first["name"])
	}
	schema, ok := first["inputSchema"].(map[string]interface{})
	if !ok {
		t.Fatalf("peer_ask has no inputSchema object: %+v", first)
	}
	props, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("inputSchema has no properties: %+v", schema)
	}
	for _, want := range []string{"seat", "request", "model", "review"} {
		if _, ok := props[want]; !ok {
			t.Errorf("inputSchema.properties missing %q", want)
		}
	}
	if review, ok := props["review"].(map[string]interface{}); !ok || review["type"] != "string" {
		t.Errorf("review schema = %#v, want a string", props["review"])
	}
	required, ok := schema["required"].([]interface{})
	if !ok {
		t.Fatalf("inputSchema has no required array: %+v", schema)
	}
	reqSet := map[string]bool{}
	for _, r := range required {
		reqSet[r.(string)] = true
	}
	if reqSet["seat"] || !reqSet["request"] {
		t.Errorf("expected only request required, got %v", required)
	}
	stdout.Reset()
}

func TestToolsCallSuccess(t *testing.T) {
	blobText := "hello from the fake seat"
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("test-model"),
			Usage:           envelope.UnreportedUsage(),
		},
	}
	srv, stdout, _ := newTestServer(t, launcher)

	root := t.TempDir()
	blobPath := filepath.Join(root, "response.txt")
	writeFile(t, blobPath, blobText)
	launcher.invokeEnv.Response = &envelope.Response{
		SHA256:   "deadbeef",
		Store:    "test",
		BlobPath: blobPath,
		Bytes:    int64(len(blobText)),
	}

	call := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi"}}}`
	responses := runLines(t, srv, stdout, call)
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	resp := responses[0]
	if _, hasErr := resp["error"]; hasErr {
		t.Fatalf("tools/call returned a JSON-RPC error: %+v", resp)
	}
	result, ok := resp["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("tools/call result not an object: %+v", resp)
	}
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("expected isError false/absent on success, got true: %+v", result)
	}
	content, ok := result["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("expected non-empty content, got %+v", result)
	}
	found := false
	for _, c := range content {
		block := c.(map[string]interface{})
		if text, _ := block["text"].(string); strings.Contains(text, blobText) {
			found = true
		}
	}
	if !found {
		t.Errorf("expected content to include response body %q, got %+v", blobText, content)
	}
	stdout.Reset()
}

func TestToolsCallRefusalIsToolError(t *testing.T) {
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  fence.Violation{Slat: fence.SlatLedger, Requested: "write", CeilingMode: "none"},
		fenceCeil: nil,
	}
	srv, stdout, _ := newTestServer(t, launcher)

	call := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi"}}}`
	responses := runLines(t, srv, stdout, call)
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	resp := responses[0]
	if _, hasErr := resp["error"]; hasErr {
		t.Fatalf("expected a normal JSON-RPC result carrying a tool error, not a JSON-RPC error: %+v", resp)
	}
	result, ok := resp["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("tools/call result not an object: %+v", resp)
	}
	isErr, _ := result["isError"].(bool)
	if !isErr {
		t.Fatalf("REFUSAL MUST BE isError:true — a model reads a success envelope as success. Got: %+v", result)
	}
	content, ok := result["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("expected non-empty content on the error result, got %+v", result)
	}
	joined := ""
	for _, c := range content {
		joined += c.(map[string]interface{})["text"].(string) + "\n"
	}
	if !strings.Contains(joined, "fence_violation") {
		t.Errorf("expected the fence_violation error code verbatim in content, got: %s", joined)
	}
	if !strings.Contains(joined, "exceeds enforceable ceiling") {
		t.Errorf("expected the driver's diagnostic text verbatim in content, got: %s", joined)
	}
	stdout.Reset()
}

func TestToolsCallAnswerTextExcludesInternalDiagnostics(t *testing.T) {
	blobText := "ok"
	root := t.TempDir()
	blobPath := filepath.Join(root, "response.txt")
	writeFile(t, blobPath, blobText)

	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("test-model"),
			Usage:           envelope.UnreportedUsage(),
			Response: &envelope.Response{
				SHA256: "deadbeef", Store: "test", BlobPath: blobPath, Bytes: int64(len(blobText)),
			},
		},
	}
	srv, stdout, _ := newTestServer(t, launcher)

	call := `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi"}}}`
	responses := runLines(t, srv, stdout, call)
	result := responses[0]["result"].(map[string]interface{})
	content := result["content"].([]interface{})
	if len(content) < 1 || content[0].(map[string]interface{})["type"] != "text" {
		t.Fatalf("success content=%v, want one answer-first text block", content)
	}
	for _, c := range content[1:] {
		if c.(map[string]interface{})["type"] != "resource_link" {
			t.Fatalf("success content=%v, want only resource_link blocks after the text", content)
		}
	}
	text := content[0].(map[string]interface{})["text"].(string)
	if !strings.HasPrefix(text, providerAnswerPrefix+blobText) || strings.Contains(text, "fence honor") || strings.Contains(text, "reason=") {
		t.Errorf("answer text must lead with the trust label, then omit successful driver diagnostics, got: %s", text)
	}
}

func TestToolsCallExplicitModelShortCircuitsResolveLauncher(t *testing.T) {
	blobText := "hello from the fake seat"
	root := t.TempDir()
	blobPath := filepath.Join(root, "response.txt")
	writeFile(t, blobPath, blobText)

	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gpt-5.6-sol"),
			Usage:           envelope.UnreportedUsage(),
			Response: &envelope.Response{
				SHA256: "deadbeef", Store: "test", BlobPath: blobPath, Bytes: int64(len(blobText)),
			},
		},
	}
	srv, stdout, _ := newTestServer(t, launcher)

	call := `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi","model":"gpt-5.6-sol"}}}`
	responses := runLines(t, srv, stdout, call)
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d", len(responses))
	}
	result, ok := responses[0]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("tools/call result not an object: %+v", responses[0])
	}
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("expected isError false/absent, got true: %+v", result)
	}
	structured := result["structuredContent"].(map[string]interface{})
	model := structured["model"].(map[string]interface{})
	if model["requested"] != "gpt-5.6-sol" {
		t.Errorf("expected the explicit model in structuredContent, got: %v", model)
	}
}

func TestToolsCallDeprecatedSeatAliasRejected(t *testing.T) {
	srv, stdout, _, root := newTestServerWithRoot(t, &fakeLauncher{seat: "claude"})
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"claude-consult","request":"hi"}}}`)
	result := responses[0]["result"].(map[string]interface{})
	if result["isError"] != true {
		t.Fatalf("retired MCP alias admitted: %v", result)
	}
	encoded, _ := json.Marshal(result)
	if !strings.Contains(string(encoded), "use") || !strings.Contains(string(encoded), "claude") {
		t.Fatalf("replacement absent: %s", encoded)
	}
	if _, err := os.Stat(filepath.Join(root, "registry")); !os.IsNotExist(err) {
		t.Fatalf("alias rejection wrote registry: %v", err)
	}
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestOversizedResponseIsTruncatedWithAnAnnouncedMarker(t *testing.T) {
	blobText := strings.Repeat("A very long seat response. ", 20000)
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("test-model"),
			Usage:           envelope.UnreportedUsage(),
		},
	}
	srv, stdout, _ := newTestServer(t, launcher)
	blocks := callAskBlocks(t, srv, stdout, launcher, blobText)

	joined := strings.Join(blocks, "\n")
	if !strings.Contains(joined, "RESPONSE TRUNCATED") {
		t.Fatalf("an oversized response must announce its own truncation:\n%s", firstBytes(joined, 600))
	}
	if len(joined) >= len(blobText) {
		t.Fatalf("result is %d bytes for a %d-byte body — nothing was truncated", len(joined), len(blobText))
	}
	if len(joined) > srv.outputBudgetBytes() {
		t.Fatalf("result is %d bytes, over the %d-byte budget", len(joined), srv.outputBudgetBytes())
	}
	noticeAt, bodyAt := strings.Index(joined, "RESPONSE TRUNCATED"), strings.Index(joined, "A very long seat response.")
	wantBodyAt := len(providerAnswerPrefix)
	if noticeAt < 0 || bodyAt != wantBodyAt || noticeAt < bodyAt {
		t.Fatalf("answer must start right after the trust label, before the truncation notice: body=%d want_body=%d notice=%d", bodyAt, wantBodyAt, noticeAt)
	}
	if strings.Contains(joined, "response_blob=") || strings.Contains(joined, "Full response:") || !strings.Contains(joined, "Continue with peer_result id ") {
		t.Fatalf("truncated result leaked a blob path or hid recovery guidance:\n%s", firstBytes(joined, 600))
	}
}

func TestResponseWithinBudgetIsUnchangedAndUnmarked(t *testing.T) {
	blobText := "a short answer that fits comfortably"
	launcher := &fakeLauncher{
		seat: "codex",
		invokeEnv: &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			Status:          envelope.StatusSuccess,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("test-model"),
			Usage:           envelope.UnreportedUsage(),
		},
	}
	srv, stdout, _ := newTestServer(t, launcher)
	blocks := callAskBlocks(t, srv, stdout, launcher, blobText)

	joined := strings.Join(blocks, "\n")
	if strings.Contains(joined, "RESPONSE TRUNCATED") {
		t.Fatalf("a response inside the budget must not be marked truncated:\n%s", joined)
	}
	if !strings.HasPrefix(joined, providerAnswerPrefix+blobText+"\n\nAnswered by: ") {
		t.Fatalf("body = %q, want the trust label, then the answer, then its receipt", joined)
	}
}

func TestOutputBudgetHonorsHostCeiling(t *testing.T) {
	cases := []struct {
		env  string
		want int
	}{
		{"", defaultMaxOutputTokens * bytesPerTokenFloor},
		{"1000", 1000 * bytesPerTokenFloor},
		{"not-a-number", defaultMaxOutputTokens * bytesPerTokenFloor},
		{"0", defaultMaxOutputTokens * bytesPerTokenFloor},
		{"-5", defaultMaxOutputTokens * bytesPerTokenFloor},
	}
	for _, tc := range cases {
		srv := New(Config{Getenv: func(string) string { return tc.env }})
		if got := srv.outputBudgetBytes(); got != tc.want {
			t.Errorf("MAX_MCP_OUTPUT_TOKENS=%q budget = %d, want %d", tc.env, got, tc.want)
		}
	}
}

func TestTruncationLandsOnARuneBoundary(t *testing.T) {
	body := strings.Repeat("é", 100) // two bytes per rune
	kept, notice, truncated := truncateBody(body, 51, "/tmp/blob", 25000)
	if !truncated || notice == "" {
		t.Fatal("a body over budget must report truncation")
	}
	if !utf8.ValidString(kept) {
		t.Fatalf("kept prefix is not valid UTF-8: %q", kept)
	}
	if len(kept) != 50 {
		t.Fatalf("kept %d bytes, want the 50 that end on a rune boundary", len(kept))
	}
}

func callAskBlocks(t *testing.T, srv *Server, stdout *bytes.Buffer, launcher *fakeLauncher, blobText string) []string {
	t.Helper()
	blobDir := t.TempDir()
	blobPath := filepath.Join(blobDir, "response.txt")
	if err := os.WriteFile(blobPath, []byte(blobText), 0o644); err != nil {
		t.Fatal(err)
	}
	launcher.invokeEnv.Response = &envelope.Response{
		SHA256:   "deadbeef",
		Store:    "test",
		BlobPath: blobPath,
		Bytes:    int64(len(blobText)),
	}

	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"go"}}}`,
	)
	if len(responses) != 1 {
		t.Fatalf("expected 1 response, got %d: %+v", len(responses), responses)
	}
	result, ok := responses[0]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("no result object: %+v", responses[0])
	}
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("tool call reported an error: %+v", result)
	}
	content, ok := result["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("no content blocks: %+v", result)
	}
	var blocks []string
	for _, raw := range content {
		block, ok := raw.(map[string]interface{})
		if !ok {
			t.Fatalf("content block not an object: %+v", raw)
		}
		if block["type"] == "resource_link" {
			continue
		}
		blocks = append(blocks, block["text"].(string))
	}
	return blocks
}

func firstBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func TestInitializeEchoesASupportedRequestedVersion(t *testing.T) {
	for _, want := range supportedVersions {
		if want == versionModern {
			continue
		}
		srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		responses := runLines(t, srv, stdout,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+want+`"}}`)
		got := responses[0]["result"].(map[string]interface{})["protocolVersion"]
		if got != want {
			t.Errorf("client asked %q, server answered %q — must echo a version it supports", want, got)
		}
	}
}

func TestInitializeFallsBackToALegacyEraVersion(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`)
	got := responses[0]["result"].(map[string]interface{})["protocolVersion"].(string)
	if !supportsVersion(got) {
		t.Fatalf("fallback %q is not a version this server supports", got)
	}
	if got == versionModern {
		t.Fatalf("fallback answered %q — the revision that removed the handshake the client just used", got)
	}
}

func TestModernRequestWithUnsupportedVersionReturnsTypedError(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"1900-01-01","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	rpcErr, ok := responses[0]["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected an error response: %+v", responses[0])
	}
	if rpcErr["code"] != float64(codeUnsupportedProtocolVersion) {
		t.Errorf("code = %v, want %d", rpcErr["code"], codeUnsupportedProtocolVersion)
	}
	if rpcErr["message"] != "Unsupported protocol version" {
		t.Errorf("message = %v, want the spec's literal string", rpcErr["message"])
	}
	data, ok := rpcErr["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("error carries no data naming supported versions: %+v", rpcErr)
	}
	if data["requested"] != "1900-01-01" {
		t.Errorf("data.requested = %v, want the version echoed back", data["requested"])
	}
	supported, ok := data["supported"].([]interface{})
	if !ok || len(supported) != len(supportedVersions) {
		t.Fatalf("data.supported = %v, want every version this server serves", data["supported"])
	}
}

func TestModernRequestMissingClientCapabilitiesIsRejected(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`)
	rpcErr, ok := responses[0]["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("a malformed modern request must be rejected, got: %+v", responses[0])
	}
	if rpcErr["code"] != float64(-32602) {
		t.Errorf("code = %v, want -32602 (invalid params)", rpcErr["code"])
	}
}

func TestResultShapeFollowsTheRequestEra(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	modern := responses[0]["result"].(map[string]interface{})
	if modern["resultType"] != resultTypeComplete {
		t.Errorf("modern resultType = %v, want %q (required)", modern["resultType"], resultTypeComplete)
	}
	if modern["cacheScope"] != cacheScopePublic {
		t.Errorf("modern cacheScope = %v, want %q", modern["cacheScope"], cacheScopePublic)
	}
	ttl, ok := modern["ttlMs"].(float64)
	if !ok || ttl < 0 {
		t.Errorf("modern ttlMs = %v, want a non-negative integer", modern["ttlMs"])
	}
	meta, ok := modern["_meta"].(map[string]interface{})
	if !ok || meta["io.modelcontextprotocol/serverInfo"] == nil {
		t.Errorf("modern result must identify the server in _meta: %+v", modern["_meta"])
	}

	legacy := responses[1]["result"].(map[string]interface{})
	for _, modernOnly := range []string{"resultType", "cacheScope", "ttlMs", "_meta"} {
		if _, present := legacy[modernOnly]; present {
			t.Errorf("legacy result carries modern-only field %q: %+v", modernOnly, legacy)
		}
	}
}

func TestServerDiscoverIdentifiesAModernServer(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":"discover-1","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}}}}}`)
	result, ok := responses[0]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("server/discover must return a DiscoverResult, got: %+v", responses[0])
	}
	if result["resultType"] != resultTypeComplete {
		t.Errorf("resultType = %v, want %q (required)", result["resultType"], resultTypeComplete)
	}
	versions, ok := result["supportedVersions"].([]interface{})
	if !ok || len(versions) != len(supportedVersions) {
		t.Fatalf("supportedVersions = %v, want every version this server serves", result["supportedVersions"])
	}
	for i, v := range versions {
		if v != supportedVersions[i] {
			t.Errorf("supportedVersions[%d] = %v, want %q", i, v, supportedVersions[i])
		}
	}
	capabilities, ok := result["capabilities"].(map[string]interface{})
	if !ok || capabilities["tools"] == nil {
		t.Fatalf("capabilities must declare tools: %+v", result["capabilities"])
	}
	if _, present := capabilities["extensions"]; present {
		t.Errorf("capabilities advertise extensions this server does not implement: %+v", capabilities["extensions"])
	}
	if result["cacheScope"] != cacheScopePublic {
		t.Errorf("cacheScope = %v, want %q", result["cacheScope"], cacheScopePublic)
	}
	if ttl, ok := result["ttlMs"].(float64); !ok || ttl < 0 {
		t.Errorf("ttlMs = %v, want a non-negative integer", result["ttlMs"])
	}
	meta, ok := result["_meta"].(map[string]interface{})
	if !ok || meta["io.modelcontextprotocol/serverInfo"] == nil {
		t.Errorf("DiscoverResult must identify the server in _meta: %+v", result["_meta"])
	}
}

func TestServerDiscoverWithUnsupportedVersionStaysModern(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	rpcErr, ok := responses[0]["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected an error response: %+v", responses[0])
	}
	if rpcErr["code"] != float64(codeUnsupportedProtocolVersion) {
		t.Errorf("code = %v, want %d so a probing client stays modern", rpcErr["code"], codeUnsupportedProtocolVersion)
	}
}

func TestServerDiscoverIsModernOnlyAndLegacyHandshakeStillWorks(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, stdout,
		`{"jsonrpc":"2.0","id":1,"method":"server/discover"}`,
		`{"jsonrpc":"2.0","id":2,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
	)
	if rpcErr, ok := responses[0]["error"].(map[string]interface{}); !ok || rpcErr["code"] != float64(-32601) {
		t.Errorf("legacy server/discover = %+v, want -32601: legacy revisions define no such method", responses[0])
	}
	if _, ok := responses[1]["result"].(map[string]interface{}); !ok {
		t.Errorf("modern probe failed: %+v", responses[1])
	}
	initResult, ok := responses[2]["result"].(map[string]interface{})
	if !ok || initResult["protocolVersion"] != "2025-11-25" {
		t.Errorf("legacy initialize after a probe = %+v, want it to negotiate 2025-11-25", responses[2])
	}
	if _, present := initResult["resultType"]; present {
		t.Errorf("legacy initialize carries modern-only resultType: %+v", initResult)
	}
}
