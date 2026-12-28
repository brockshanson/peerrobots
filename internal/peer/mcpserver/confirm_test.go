package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newConfirmTestServer(t *testing.T) (*Server, *bytes.Buffer) {
	t.Helper()
	srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(key string) string {
		if key == experimentalEnv || key == confirmProbeEnv {
			return "1"
		}
		return ""
	}
	return srv, out
}

func confirmCallLine(t *testing.T, id interface{}, args map[string]interface{}, state string, action string) string {
	t.Helper()
	responses := map[string]interface{}{}
	if state != "" {
		content := map[string]interface{}{}
		if action == string(DecisionAccept) {
			content["confirm"] = true
		}
		responses[confirmInputID] = map[string]interface{}{"action": action, "content": content}
	}
	return confirmCallLineWithResponses(t, id, args, state, responses)
}

func confirmCallLineWithResponses(t *testing.T, id interface{}, args map[string]interface{}, state string, responses map[string]interface{}) string {
	t.Helper()
	params := map[string]interface{}{
		"_meta": map[string]interface{}{
			metaProtocolVersion:    versionModern,
			metaClientCapabilities: map[string]interface{}{},
		},
		"name":      peerConfirmProbeTool.Name,
		"arguments": args,
	}
	if state != "" {
		params["requestState"] = state
		params["inputResponses"] = responses
	}
	b, err := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func oneResponse(t *testing.T, srv *Server, out *bytes.Buffer, line string) map[string]interface{} {
	t.Helper()
	out.Reset()
	responses := runLines(t, srv, out, line)
	if len(responses) != 1 {
		t.Fatalf("responses = %#v, want one", responses)
	}
	return responses[0]
}

func resultObject(t *testing.T, response map[string]interface{}) map[string]interface{} {
	t.Helper()
	result, ok := response["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("response has no result object: %#v", response)
	}
	return result
}

func startModernConfirmation(t *testing.T, srv *Server, out *bytes.Buffer, args map[string]interface{}) string {
	t.Helper()
	result := resultObject(t, oneResponse(t, srv, out, confirmCallLine(t, "first", args, "", "")))
	if result["resultType"] != resultTypeInputRequired {
		t.Fatalf("first resultType = %#v, want %q: %#v", result["resultType"], resultTypeInputRequired, result)
	}
	requests, ok := result["inputRequests"].(map[string]interface{})
	if !ok || len(requests) != 1 {
		t.Fatalf("inputRequests = %#v, want one request", result["inputRequests"])
	}
	request, ok := requests[confirmInputID].(map[string]interface{})
	if !ok || request["mode"] != "form" || !strings.Contains(request["message"].(string), "probe") {
		t.Fatalf("confirmation request = %#v", requests[confirmInputID])
	}
	schema, ok := request["requestedSchema"].(map[string]interface{})
	if !ok {
		t.Fatalf("requestedSchema = %#v", request["requestedSchema"])
	}
	properties, _ := schema["properties"].(map[string]interface{})
	confirm, _ := properties["confirm"].(map[string]interface{})
	if confirm["type"] != "boolean" {
		t.Fatalf("confirmation form has no boolean confirm field: %#v", schema)
	}
	state, _ := result["requestState"].(string)
	if state == "" {
		t.Fatalf("input_required omitted requestState: %#v", result)
	}
	return state
}

func probeDecision(t *testing.T, response map[string]interface{}) string {
	t.Helper()
	result := resultObject(t, response)
	if resultType, modern := result["resultType"]; modern && resultType != resultTypeComplete {
		t.Fatalf("completed probe resultType = %#v: %#v", result["resultType"], result)
	}
	structured, ok := result["structuredContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("probe omitted structured decision: %#v", result)
	}
	decision, _ := structured["decision"].(string)
	return decision
}

func requireProbeError(t *testing.T, response map[string]interface{}, code string) {
	t.Helper()
	result := resultObject(t, response)
	if result["isError"] != true {
		t.Fatalf("probe did not refuse: %#v", result)
	}
	content, _ := result["content"].([]interface{})
	if len(content) != 1 {
		t.Fatalf("refusal content = %#v", result["content"])
	}
	block, _ := content[0].(map[string]interface{})
	if text, _ := block["text"].(string); !strings.Contains(text, code) {
		t.Fatalf("refusal %q omits stable code %q", text, code)
	}
}

func TestModernConfirmationAcceptDeclineCancel(t *testing.T) {
	for _, action := range []DecisionAction{DecisionAccept, DecisionDecline, DecisionCancel} {
		t.Run(string(action), func(t *testing.T) {
			srv, out := newConfirmTestServer(t)
			state := startModernConfirmation(t, srv, out, map[string]interface{}{})
			response := oneResponse(t, srv, out, confirmCallLine(t, "retry", map[string]interface{}{}, state, string(action)))
			if got := probeDecision(t, response); got != string(action) {
				t.Fatalf("decision = %q, want %q", got, action)
			}
		})
	}
}

func TestModernConfirmationAcceptRequiresCheckedBoolean(t *testing.T) {
	t.Run("false declines", func(t *testing.T) {
		srv, out := newConfirmTestServer(t)
		state := startModernConfirmation(t, srv, out, map[string]interface{}{})
		line := confirmCallLineWithResponses(t, "retry", map[string]interface{}{}, state, map[string]interface{}{
			confirmInputID: map[string]interface{}{"action": DecisionAccept, "content": map[string]interface{}{"confirm": false}},
		})
		if got := probeDecision(t, oneResponse(t, srv, out, line)); got != string(DecisionDecline) {
			t.Fatalf("unchecked acceptance decision = %q, want decline", got)
		}
	})

	t.Run("missing field refuses", func(t *testing.T) {
		srv, out := newConfirmTestServer(t)
		state := startModernConfirmation(t, srv, out, map[string]interface{}{})
		line := confirmCallLineWithResponses(t, "retry", map[string]interface{}{}, state, map[string]interface{}{
			confirmInputID: map[string]interface{}{"action": DecisionAccept, "content": map[string]interface{}{}},
		})
		requireProbeError(t, oneResponse(t, srv, out, line), confirmCodeResponseInvalid)
	})
}

func TestModernConfirmationRejectsExpiredState(t *testing.T) {
	srv, out := newConfirmTestServer(t)
	now := time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC)
	srv.confirm.now = func() time.Time { return now }
	state := startModernConfirmation(t, srv, out, map[string]interface{}{})
	now = now.Add(confirmStateTTL + time.Second)
	requireProbeError(t, oneResponse(t, srv, out, confirmCallLine(t, "retry", map[string]interface{}{}, state, string(DecisionAccept))), confirmCodeExpired)
}

func TestModernConfirmationRejectsTamperedState(t *testing.T) {
	srv, out := newConfirmTestServer(t)
	state := startModernConfirmation(t, srv, out, map[string]interface{}{})
	raw, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)/2] ^= 1
	state = base64.RawURLEncoding.EncodeToString(raw)
	requireProbeError(t, oneResponse(t, srv, out, confirmCallLine(t, "retry", map[string]interface{}{}, state, string(DecisionAccept))), confirmCodeStateInvalid)
}

func TestModernConfirmationRejectsReplay(t *testing.T) {
	srv, out := newConfirmTestServer(t)
	state := startModernConfirmation(t, srv, out, map[string]interface{}{})
	if got := probeDecision(t, oneResponse(t, srv, out, confirmCallLine(t, "accepted", map[string]interface{}{}, state, string(DecisionAccept)))); got != string(DecisionAccept) {
		t.Fatalf("first decision = %q", got)
	}
	requireProbeError(t, oneResponse(t, srv, out, confirmCallLine(t, "replay", map[string]interface{}{}, state, string(DecisionAccept))), confirmCodeReplay)
}

func TestModernConfirmationBindsCanonicalArguments(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	prompt := Prompt{Message: "confirm test"}
	first, err := srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{}`), Params: modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{}}, "", nil), Era: eraModern}, prompt)
	if err != nil {
		t.Fatal(err)
	}
	_, err = srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{"changed":true}`), Params: confirmationRetryParams(t, first.Interim.RequestState), Era: eraModern}, prompt)
	if confirmationErrorCode(err) != confirmCodeArgumentsMismatch {
		t.Fatalf("changed arguments error = %v, want %s", err, confirmCodeArgumentsMismatch)
	}
}

func modernConfirmationParams(t *testing.T, capabilities map[string]interface{}, state string, responses map[string]interface{}) json.RawMessage {
	t.Helper()
	params := map[string]interface{}{
		"_meta": map[string]interface{}{
			metaProtocolVersion:    versionModern,
			metaClientCapabilities: capabilities,
		},
	}
	if state != "" {
		params["requestState"] = state
		params["inputResponses"] = responses
	}
	b, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func confirmationRetryParams(t *testing.T, state string) json.RawMessage {
	t.Helper()
	return modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{"form": map[string]interface{}{}}}, state, map[string]interface{}{
		confirmInputID: map[string]interface{}{"action": DecisionAccept, "content": map[string]interface{}{"confirm": true}},
	})
}

func confirmationErrorCode(err error) string {
	if typed, ok := err.(*ConfirmationError); ok {
		return typed.Code
	}
	return ""
}

func TestModernConfirmationCanonicalizesArgumentsAndBindsAction(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	prompt := Prompt{Message: "confirm test", Binding: []byte("plan-and-oids")}
	first, err := srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{"a":1,"b":2}`), Params: modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{}}, "", nil), Era: eraModern}, prompt)
	if err != nil || first.Interim == nil {
		t.Fatalf("first confirmation = %#v, %v", first, err)
	}
	retry := ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{"b":2,"a":1}`), Params: confirmationRetryParams(t, first.Interim.RequestState), Era: eraModern}
	decision, err := srv.Confirm(context.Background(), retry, prompt)
	if err != nil || decision.Action != DecisionAccept {
		t.Fatalf("canonically identical arguments were refused: %#v, %v", decision, err)
	}

	second, err := srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{}`), Params: modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{}}, "", nil), Era: eraModern}, prompt)
	if err != nil {
		t.Fatal(err)
	}
	changedBinding := Prompt{Message: prompt.Message, Binding: []byte("different-plan")}
	_, err = srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{}`), Params: confirmationRetryParams(t, second.Interim.RequestState), Era: eraModern}, changedBinding)
	if got := confirmationErrorCode(err); got != confirmCodeBindingMismatch {
		t.Fatalf("changed action binding error = %v (code %q), want %q", err, got, confirmCodeBindingMismatch)
	}
}

func TestModernConfirmationRejectsStateForDifferentTool(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	prompt := Prompt{Message: "confirm test", Binding: []byte("same-binding")}
	first, err := srv.Confirm(context.Background(), ConfirmationCall{Tool: "tool_a", Arguments: json.RawMessage(`{}`), Params: modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{}}, "", nil), Era: eraModern}, prompt)
	if err != nil {
		t.Fatal(err)
	}
	retry := ConfirmationCall{Tool: "tool_b", Arguments: json.RawMessage(`{}`), Params: confirmationRetryParams(t, first.Interim.RequestState), Era: eraModern}
	if _, err := srv.Confirm(context.Background(), retry, prompt); confirmationErrorCode(err) != confirmCodeStateInvalid {
		t.Fatalf("cross-tool continuation error = %v, want %s", err, confirmCodeStateInvalid)
	}
	retry.Tool = "tool_a"
	decision, err := srv.Confirm(context.Background(), retry, prompt)
	if err != nil || !decision.Accepted() {
		t.Fatalf("cross-tool refusal consumed state: decision=%#v err=%v", decision, err)
	}
}

func TestModernConfirmationRequiresOneMatchingResponse(t *testing.T) {
	t.Run("wrong response count", func(t *testing.T) {
		srv, _ := newConfirmTestServer(t)
		prompt := Prompt{Message: "confirm test"}
		first, err := srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{}`), Params: modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{}}, "", nil), Era: eraModern}, prompt)
		if err != nil {
			t.Fatal(err)
		}
		params := modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{}}, first.Interim.RequestState, map[string]interface{}{
			confirmInputID: map[string]interface{}{"action": DecisionAccept, "content": map[string]interface{}{"confirm": true}},
			"extra":        map[string]interface{}{"action": DecisionDecline},
		})
		_, err = srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{}`), Params: params, Era: eraModern}, prompt)
		if confirmationErrorCode(err) != confirmCodeStateInvalid {
			t.Fatalf("wrong response count error = %v, want %s", err, confirmCodeStateInvalid)
		}
	})

	t.Run("missing matching response", func(t *testing.T) {
		srv, _ := newConfirmTestServer(t)
		prompt := Prompt{Message: "confirm test"}
		first, err := srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{}`), Params: modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{}}, "", nil), Era: eraModern}, prompt)
		if err != nil {
			t.Fatal(err)
		}
		params := modernConfirmationParams(t, map[string]interface{}{"elicitation": map[string]interface{}{}}, first.Interim.RequestState, map[string]interface{}{
			"other": map[string]interface{}{"action": DecisionDecline},
		})
		_, err = srv.Confirm(context.Background(), ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{}`), Params: params, Era: eraModern}, prompt)
		if confirmationErrorCode(err) != confirmCodeResponseInvalid || !strings.Contains(err.Error(), "omitted the requested confirmation") {
			t.Fatalf("missing matching response error = %v", err)
		}
	})
}

func TestModernConfirmationRequiresFormElicitationCapability(t *testing.T) {
	for _, tc := range []struct {
		name         string
		capabilities map[string]interface{}
		want         bool
	}{
		{name: "missing", capabilities: map[string]interface{}{}},
		{name: "url only", capabilities: map[string]interface{}{"elicitation": map[string]interface{}{"url": map[string]interface{}{}}}},
		{name: "empty backward compatible declaration", capabilities: map[string]interface{}{"elicitation": map[string]interface{}{}}, want: true},
		{name: "form", capabilities: map[string]interface{}{"elicitation": map[string]interface{}{"form": map[string]interface{}{}}}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newConfirmTestServer(t)
			decision, err := srv.Confirm(context.Background(), ConfirmationCall{
				Tool: "test_tool", Arguments: json.RawMessage(`{}`), Params: modernConfirmationParams(t, tc.capabilities, "", nil), Era: eraModern,
			}, Prompt{Message: "confirm test"})
			if tc.want {
				if err != nil || decision.Interim == nil {
					t.Fatalf("capability %#v refused: decision=%#v err=%v", tc.capabilities, decision, err)
				}
				return
			}
			if !errors.Is(err, ErrElicitationUnavailable) {
				t.Fatalf("capability %#v error = %v, want ErrElicitationUnavailable", tc.capabilities, err)
			}
		})
	}
}

func TestModernConfirmationCapabilityBypassIsProbeOnly(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	_, err := srv.Confirm(context.Background(), ConfirmationCall{
		Tool: "destructive_tool", Arguments: json.RawMessage(`{}`), Params: modernConfirmationParams(t, map[string]interface{}{}, "", nil), Era: eraModern,
	}, Prompt{Message: "confirm test"}, allowProbeWithoutElicitationCapability)
	if !errors.Is(err, ErrElicitationUnavailable) {
		t.Fatalf("non-probe capability bypass error = %v, want ErrElicitationUnavailable", err)
	}
}

func TestDecisionAcceptedOnlyForExplicitAccept(t *testing.T) {
	for _, action := range []DecisionAction{"", DecisionDecline, DecisionCancel, DecisionInputRequired, DecisionAccept} {
		if got, want := (Decision{Action: action}).Accepted(), action == DecisionAccept; got != want {
			t.Fatalf("action %q Accepted() = %t, want %t", action, got, want)
		}
	}
}

func TestCompletedAndInterimConfirmationResultsSerializeSeparately(t *testing.T) {
	for _, content := range [][]contentBlock{nil, {}} {
		encoded, err := json.Marshal(&toolResult{Content: content})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(encoded, []byte(`"content":`)) {
			t.Fatalf("completed result omitted required content: %s", encoded)
		}
	}

	srv, _ := newConfirmTestServer(t)
	statusCalls := 0
	srv.cfg.AttentionFooter = true
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		statusCalls++
		return []byte(`{"rows":[]}`), nil, nil
	}
	params := modernConfirmationParams(t, map[string]interface{}{}, "", nil)
	var call map[string]interface{}
	if err := json.Unmarshal(params, &call); err != nil {
		t.Fatal(err)
	}
	call["name"] = peerConfirmProbeTool.Name
	call["arguments"] = map[string]interface{}{}
	params, _ = json.Marshal(call)
	result, rpcErr := srv.handleToolsCall(context.Background(), params, eraModern)
	if rpcErr != nil {
		t.Fatalf("probe: %+v", rpcErr)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte(`"content"`)) {
		t.Fatalf("interim result carried completed-result content: %s", encoded)
	}
	if statusCalls != 0 {
		t.Fatalf("interim result triggered %d attention reads, want zero", statusCalls)
	}
}

func TestConfirmProbeRequiresBothGates(t *testing.T) {
	for _, enabled := range []map[string]string{
		{},
		{experimentalEnv: "1"},
		{confirmProbeEnv: "1"},
		{experimentalEnv: "1", confirmProbeEnv: "1"},
	} {
		srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		srv.cfg.Getenv = func(key string) string { return enabled[key] }
		response := oneResponse(t, srv, out, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		tools := resultObject(t, response)["tools"].([]interface{})
		found := false
		for _, raw := range tools {
			if raw.(map[string]interface{})["name"] == peerConfirmProbeTool.Name {
				found = true
			}
		}
		want := enabled[experimentalEnv] == "1" && enabled[confirmProbeEnv] == "1"
		if found != want {
			t.Fatalf("gates %#v: probe listed=%t, want %t", enabled, found, want)
		}
	}
}

func TestConfirmProbeCallRequiresBothGates(t *testing.T) {
	for _, enabled := range []map[string]string{{}, {experimentalEnv: "1"}, {confirmProbeEnv: "1"}} {
		srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		srv.cfg.Getenv = func(key string) string { return enabled[key] }
		response := oneResponse(t, srv, out, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_confirm_probe","arguments":{}}}`)
		result := resultObject(t, response)
		text, _ := json.Marshal(result)
		if result["isError"] != true || !strings.Contains(string(text), "not enabled on this server") {
			t.Fatalf("gates %#v allowed unlisted probe call: %#v", enabled, result)
		}
	}
}

type confirmWireClient struct {
	in     *os.File
	frames chan map[string]interface{}
	done   chan error
}

func startConfirmWireClient(t *testing.T, srv *Server) *confirmWireClient {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	srv.cfg.Stdin, srv.cfg.Stdout = inR, outW
	c := &confirmWireClient{in: inW, frames: make(chan map[string]interface{}, 32), done: make(chan error, 1)}
	go func() {
		scanner := bufio.NewScanner(outR)
		for scanner.Scan() {
			var frame map[string]interface{}
			if json.Unmarshal(scanner.Bytes(), &frame) == nil {
				c.frames <- frame
			}
		}
		close(c.frames)
	}()
	go func() {
		c.done <- srv.Run(context.Background())
		_ = outW.Close()
	}()
	t.Cleanup(func() { _ = inW.Close() })
	return c
}

func (c *confirmWireClient) send(t *testing.T, frame interface{}) {
	t.Helper()
	b, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if _, err := c.in.Write(b); err != nil {
		t.Fatal(err)
	}
}

func (c *confirmWireClient) receive(t *testing.T) map[string]interface{} {
	t.Helper()
	select {
	case frame := <-c.frames:
		if frame == nil {
			t.Fatal("MCP output closed before the expected frame")
		}
		return frame
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for MCP frame")
		return nil
	}
}

func (c *confirmWireClient) close(t *testing.T) {
	t.Helper()
	_ = c.in.Close()
	select {
	case err := <-c.done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop after EOF")
	}
}

func legacyInit(capable bool) map[string]interface{} {
	caps := map[string]interface{}{}
	if capable {
		caps["elicitation"] = map[string]interface{}{}
	}
	return map[string]interface{}{"jsonrpc": "2.0", "id": "init", "method": "initialize", "params": map[string]interface{}{"protocolVersion": versionInterim, "capabilities": caps}}
}

func legacyProbeCall(id string) map[string]interface{} {
	return map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]interface{}{"name": peerConfirmProbeTool.Name, "arguments": map[string]interface{}{}}}
}

func responseID(frame map[string]interface{}) interface{} { return frame["id"] }

func TestLegacyConfirmationAcceptDecline(t *testing.T) {
	for _, action := range []DecisionAction{DecisionAccept, DecisionDecline} {
		t.Run(string(action), func(t *testing.T) {
			srv, _ := newConfirmTestServer(t)
			client := startConfirmWireClient(t, srv)
			client.send(t, legacyInit(true))
			_ = client.receive(t)
			client.send(t, legacyProbeCall("call"))
			request := client.receive(t)
			if request["method"] != "elicitation/create" {
				t.Fatalf("server request = %#v", request)
			}
			params, ok := request["params"].(map[string]interface{})
			if !ok || params["mode"] != "form" || !strings.Contains(params["message"].(string), "probe") {
				t.Fatalf("elicitation params = %#v", request["params"])
			}
			schema, _ := params["requestedSchema"].(map[string]interface{})
			properties, _ := schema["properties"].(map[string]interface{})
			confirm, _ := properties[confirmInputID].(map[string]interface{})
			if confirm["type"] != "boolean" {
				t.Fatalf("legacy form has no boolean confirmation: %#v", schema)
			}
			content := map[string]interface{}{}
			if action == DecisionAccept {
				content["confirm"] = true
			}
			client.send(t, map[string]interface{}{"jsonrpc": "2.0", "id": responseID(request), "result": map[string]interface{}{"action": action, "content": content}})
			if got := probeDecision(t, client.receive(t)); got != string(action) {
				t.Fatalf("decision = %q, want %q", got, action)
			}
			client.close(t)
		})
	}
}

func TestLegacyJuneConfirmationUsesItsFormShape(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	client := startConfirmWireClient(t, srv)
	init := legacyInit(true)
	init["params"].(map[string]interface{})["protocolVersion"] = versionLegacy
	client.send(t, init)
	_ = client.receive(t)
	client.send(t, legacyProbeCall("call"))
	request := client.receive(t)
	params, ok := request["params"].(map[string]interface{})
	if !ok || params["requestedSchema"] == nil {
		t.Fatalf("June elicitation params = %#v", request["params"])
	}
	if _, hasMode := params["mode"]; hasMode {
		t.Fatalf("June elicitation carries the later mode field: %#v", params)
	}
	client.send(t, map[string]interface{}{"jsonrpc": "2.0", "id": responseID(request), "result": map[string]interface{}{"action": DecisionCancel}})
	if got := probeDecision(t, client.receive(t)); got != string(DecisionCancel) {
		t.Fatalf("decision = %q, want cancel", got)
	}
	client.close(t)
}

func TestLegacyConfirmationTimeoutAndNoCapability(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		srv, _ := newConfirmTestServer(t)
		srv.confirm.legacyTimeout = 25 * time.Millisecond
		client := startConfirmWireClient(t, srv)
		client.send(t, legacyInit(true))
		_ = client.receive(t)
		client.send(t, legacyProbeCall("call"))
		request := client.receive(t)
		if request["method"] != "elicitation/create" {
			t.Fatalf("server request = %#v", request)
		}
		cancelled := client.receive(t)
		if cancelled["method"] != "notifications/cancelled" {
			t.Fatalf("timeout cancellation = %#v", cancelled)
		}
		cancelParams, _ := cancelled["params"].(map[string]interface{})
		if cancelParams["requestId"] != responseID(request) {
			t.Fatalf("timeout cancellation requestId = %#v, want %#v", cancelParams["requestId"], responseID(request))
		}
		requireProbeError(t, client.receive(t), confirmCodeTimeout)
		assertNoPendingRequests(t, srv)
		client.close(t)
	})

	t.Run("no capability", func(t *testing.T) {
		srv, _ := newConfirmTestServer(t)
		client := startConfirmWireClient(t, srv)
		client.send(t, legacyInit(false))
		_ = client.receive(t)
		client.send(t, legacyProbeCall("call"))
		requireProbeError(t, client.receive(t), confirmCodeUnavailable)
		client.close(t)
	})
}

func assertNoPendingRequests(t *testing.T, srv *Server) {
	t.Helper()
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.pending) != 0 {
		t.Fatalf("pending requests after completion = %#v", srv.pending)
	}
}

func TestLegacyConfirmationUnavailableSentinelAndContextCancel(t *testing.T) {
	srv, out := newConfirmTestServer(t)
	call := ConfirmationCall{Tool: "test_tool", Arguments: json.RawMessage(`{}`), Era: eraLegacy}
	prompt := Prompt{Message: "confirm test"}
	if _, err := srv.Confirm(context.Background(), call, prompt); !errors.Is(err, ErrElicitationUnavailable) {
		t.Fatalf("missing capability error = %v, want ErrElicitationUnavailable", err)
	}
	srv.mu.Lock()
	srv.legacyElicitation = true
	srv.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := srv.Confirm(ctx, call, prompt); confirmationErrorCode(err) != confirmCodeCancelled {
		t.Fatalf("cancelled confirmation error = %v, want %s", err, confirmCodeCancelled)
	}
	assertNoPendingRequests(t, srv)
	if !strings.Contains(out.String(), `"method":"notifications/cancelled"`) {
		t.Fatalf("cancelled confirmation did not dismiss host request: %s", out.String())
	}
}

func TestLegacyPendingElicitationDoesNotHoldEOF(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	srv.confirm.legacyTimeout = time.Second
	client := startConfirmWireClient(t, srv)
	client.send(t, legacyInit(true))
	_ = client.receive(t)
	client.send(t, legacyProbeCall("call"))
	if request := client.receive(t); request["method"] != "elicitation/create" {
		t.Fatalf("server request = %#v", request)
	}
	started := time.Now()
	client.close(t)
	if elapsed := time.Since(started); elapsed >= 500*time.Millisecond {
		t.Fatalf("EOF waited %v for the legacy elicitation timeout", elapsed)
	}
	assertNoPendingRequests(t, srv)
}

func TestLegacyElicitationCapabilityRequiresForm(t *testing.T) {
	for _, tc := range []struct {
		name       string
		capability map[string]interface{}
		want       bool
	}{
		{name: "empty declaration", capability: map[string]interface{}{}, want: true},
		{name: "form", capability: map[string]interface{}{"form": map[string]interface{}{}}, want: true},
		{name: "url only", capability: map[string]interface{}{"url": map[string]interface{}{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newConfirmTestServer(t)
			params, err := json.Marshal(map[string]interface{}{
				"protocolVersion": versionInterim,
				"capabilities":    map[string]interface{}{"elicitation": tc.capability},
			})
			if err != nil {
				t.Fatal(err)
			}
			srv.noteLegacyElicitation(params)
			if srv.legacyElicitation != tc.want {
				t.Fatalf("capability %#v recorded as %t, want %t", tc.capability, srv.legacyElicitation, tc.want)
			}
		})
	}
}

func TestLegacyElicitationRecordsNegotiatedVersion(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	params := json.RawMessage(`{"protocolVersion":"unsupported","capabilities":{"elicitation":{}}}`)
	srv.noteLegacyElicitation(params)
	if srv.legacyVersion != versionInterim {
		t.Fatalf("legacy version = %q, want negotiated %q", srv.legacyVersion, versionInterim)
	}
}

func TestConfirmProbeValidatesBeforeConsumingContinuation(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	raw := json.RawMessage(`{"unexpected":true}`)
	call := ConfirmationCall{Tool: peerConfirmProbeTool.Name, Arguments: raw, Params: modernConfirmationParams(t, map[string]interface{}{}, "", nil), Era: eraModern}
	state, err := srv.confirm.seal(call, Prompt{Message: "probe", Binding: []byte("peer-confirm-probe/v1")})
	if err != nil {
		t.Fatal(err)
	}
	params := modernConfirmationParams(t, map[string]interface{}{}, state, map[string]interface{}{
		confirmInputID: map[string]interface{}{"action": DecisionAccept, "content": map[string]interface{}{"confirm": true}},
	})
	result := srv.callConfirmProbe(context.Background(), raw, params, eraModern)
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(encoded, []byte("invalid arguments")) {
		t.Fatalf("invalid retry result = %s", encoded)
	}
	srv.confirm.mu.Lock()
	issued := len(srv.confirm.issued)
	srv.confirm.mu.Unlock()
	if issued != 1 {
		t.Fatalf("invalid retry left %d issued nonces, want one", issued)
	}
}

func TestLegacyRootsInterleaveWithConfirmation(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	srv.confirm.legacyTimeout = 500 * time.Millisecond
	root := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	srv.cfg.AllowWorkdirs = []string{root}
	srv.allow = srv.canonicalAllowlist()
	client := startConfirmWireClient(t, srv)
	client.send(t, map[string]interface{}{"jsonrpc": "2.0", "id": "init", "method": "initialize", "params": map[string]interface{}{"protocolVersion": versionInterim, "capabilities": map[string]interface{}{"roots": map[string]interface{}{}, "elicitation": map[string]interface{}{}}}})
	_ = client.receive(t)
	client.send(t, map[string]interface{}{"jsonrpc": "2.0", "method": "notifications/initialized"})
	rootsRequest := client.receive(t)
	if rootsRequest["method"] != "roots/list" {
		t.Fatalf("roots request = %#v", rootsRequest)
	}
	client.send(t, legacyProbeCall("call"))
	elicitRequest := client.receive(t)
	if elicitRequest["method"] != "elicitation/create" {
		t.Fatalf("elicitation request = %#v", elicitRequest)
	}
	client.send(t, map[string]interface{}{"jsonrpc": "2.0", "id": responseID(rootsRequest), "result": map[string]interface{}{"roots": []interface{}{map[string]interface{}{"uri": fileURI(root)}}}})
	client.send(t, map[string]interface{}{"jsonrpc": "2.0", "id": responseID(elicitRequest), "result": map[string]interface{}{"action": DecisionAccept, "content": map[string]interface{}{"confirm": true}}})
	if got := probeDecision(t, client.receive(t)); got != string(DecisionAccept) {
		t.Fatalf("decision = %q", got)
	}
	srv.mu.Lock()
	roots := append([]string(nil), srv.roots...)
	srv.mu.Unlock()
	want, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0] != want {
		t.Fatalf("roots = %#v, want %q", roots, want)
	}
	client.close(t)
}

func TestLegacyTwoConcurrentConfirmations(t *testing.T) {
	srv, _ := newConfirmTestServer(t)
	srv.confirm.legacyTimeout = 500 * time.Millisecond
	client := startConfirmWireClient(t, srv)
	client.send(t, legacyInit(true))
	_ = client.receive(t)
	client.send(t, legacyProbeCall("call-a"))
	client.send(t, legacyProbeCall("call-b"))
	requests := []map[string]interface{}{client.receive(t), client.receive(t)}
	for _, request := range requests {
		if request["method"] != "elicitation/create" {
			t.Fatalf("concurrent server request = %#v", request)
		}
	}
	client.send(t, map[string]interface{}{"jsonrpc": "2.0", "id": responseID(requests[1]), "result": map[string]interface{}{"action": DecisionDecline}})
	client.send(t, map[string]interface{}{"jsonrpc": "2.0", "id": responseID(requests[0]), "result": map[string]interface{}{"action": DecisionAccept, "content": map[string]interface{}{"confirm": true}}})
	got := map[string]bool{}
	for range requests {
		got[probeDecision(t, client.receive(t))] = true
	}
	if !got[string(DecisionAccept)] || !got[string(DecisionDecline)] {
		t.Fatalf("concurrent decisions = %#v", got)
	}
	client.close(t)
}
