package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

func recordingCLI(srv *Server, reply func(args []string) ([]byte, error)) *[][]string {
	var calls [][]string
	var mu sync.Mutex
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		mu.Lock()
		calls = append(calls, append([]string(nil), args...))
		mu.Unlock()
		out, err := reply(args)
		return out, nil, err
	}
	return &calls
}

const detachedObject = `{"budget":{"source":"admission"},"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","hint":"Started in the background; no answer yet."}`

func a3CLI(srv *Server, result func(args []string) ([]byte, error)) *[][]string {
	return recordingCLI(srv, func(args []string) ([]byte, error) {
		if args[0] == "ask" {
			return []byte(detachedObject), nil
		}
		return result(args)
	})
}

const timeoutObject = `{"budget":null,"kind":"timeout","engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","timeout":"5s","still_running":true,"next":["peer result eng_01m6vq5rb8qv646cmt1g839myg","peer wait eng_01m6vq5rb8qv646cmt1g839myg"],"next_check_after_seconds":5,"hint":"Still running after 5s; no answer yet. Check progress with peer_status id eng_01m6vq5rb8qv646cmt1g839myg (CLI: peer status eng_01m6vq5rb8qv646cmt1g839myg) and read the answer with peer_result id eng_01m6vq5rb8qv646cmt1g839myg once it finishes (CLI: peer result eng_01m6vq5rb8qv646cmt1g839myg)."}`

// Codex's default MCP tool timeout is 60 s; a peer_ask on the default wait
// must return before it, with room for process start and the result read.
func TestAskWaitDefaultStaysUnderCodexToolTimeout(t *testing.T) {
	if defaultAskWaitSeconds+10 > codexToolTimeoutSeconds {
		t.Fatalf("default wait %ds leaves under 10s of Codex's %ds tool timeout", defaultAskWaitSeconds, codexToolTimeoutSeconds)
	}
	if defaultAskWaitSeconds < 30 {
		t.Fatalf("default wait %ds is shorter than most answers need", defaultAskWaitSeconds)
	}
}

func TestAskWaitArgvIsDetachThenResultWait(t *testing.T) {
	detach := []string{"ask", "codex", "--detach", "--json", "--", "hi"}
	cases := []struct {
		args string
		wait string
	}{
		{`{"seat":"codex","request":"hi"}`, "45s"},
		{`{"seat":"codex","request":"hi","wait_seconds":5}`, "5s"},
		{`{"seat":"codex","request":"hi","detach":true}`, ""},
	}
	for _, c := range cases {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		calls := a3CLI(srv, func([]string) ([]byte, error) { return []byte(timeoutObject), cliExit(exitAskWaitTimeout) })
		callTool(t, srv, "peer_ask", c.args)
		if len(*calls) == 0 || !reflect.DeepEqual((*calls)[0], detach) {
			t.Errorf("%s: first argv=%q, want %q", c.args, *calls, detach)
			continue
		}
		if c.wait == "" {
			if len(*calls) != 1 {
				t.Errorf("%s: a detached ask made more calls: %q", c.args, *calls)
			}
			continue
		}
		want := []string{"result", "eng_01m6vq5rb8qv646cmt1g839myg", "--json", "--wait", c.wait, "--max-bytes"}
		if len(*calls) != 2 || len((*calls)[1]) < len(want) || !reflect.DeepEqual((*calls)[1][:len(want)], want) {
			t.Errorf("%s: read argv=%q, want prefix %q", c.args, *calls, want)
		}
	}
}

func TestAskWaitReceiptCarriesTheAskBudget(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	a3CLI(srv, func([]string) ([]byte, error) { return []byte(timeoutObject), cliExit(exitAskWaitTimeout) })
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","wait_seconds":5}`)
	got, _ := res.StructuredContent.(map[string]interface{})
	if res.IsError || got["kind"] != "timeout" || !reflect.DeepEqual(got["budget"], map[string]interface{}{"source": "admission"}) {
		t.Fatalf("receipt = %+v", res)
	}
}

func TestAskWaitOutOfRangeIsRefusedBeforeAnyCLICall(t *testing.T) {
	for _, w := range []string{"0", "-1", "601"} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
		res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","wait_seconds":`+w+`}`)
		if !res.IsError || len(*calls) != 0 {
			t.Errorf("wait_seconds=%s: isError=%v cli calls=%d, want refused with none", w, res.IsError, len(*calls))
		}
	}
}

func TestAskRequestDashIsRefusedBeforeAnyCLICall(t *testing.T) {
	for _, detach := range []bool{false, true} {
		srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
		responses := runLines(t, srv, stdout, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"-","detach":%t}}}`, detach))
		result, ok := responses[0]["result"].(map[string]interface{})
		if !ok {
			t.Fatalf("detach=%t: response=%+v, want tool result", detach, responses[0])
		}
		if result["isError"] != true || len(*calls) != 0 || !strings.Contains(contentText(t, result), `"request" must not be "-"`) {
			t.Fatalf("detach=%t: result=%+v cli calls=%q, want wire refusal before CLI", detach, result, *calls)
		}
	}
}

func TestStatusLimitZeroIsRefusedBeforeAnyCLICall(t *testing.T) {
	srv, stdout, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
	responses := runLines(t, srv, stdout, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_status","arguments":{"limit":0}}}`)
	result, ok := responses[0]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("limit=0: response=%+v, want tool result", responses[0])
	}
	if result["isError"] != true || len(*calls) != 0 || !strings.Contains(contentText(t, result), "--limit takes 1..100") {
		t.Fatalf("limit=0: result=%+v cli calls=%q, want CLI-equivalent wire refusal", result, *calls)
	}
}

func TestAskWaitTimeoutReturnsTheCLIReceipt(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	a3CLI(srv, func([]string) ([]byte, error) { return []byte(timeoutObject), cliExit(exitAskWaitTimeout) })
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","wait_seconds":5}`)
	if res.IsError {
		t.Fatalf("a wait that ran out is not a failure: %+v", res)
	}
	var want map[string]interface{}
	if err := json.Unmarshal([]byte(timeoutObject), &want); err != nil {
		t.Fatal(err)
	}
	want["budget"] = map[string]interface{}{"source": "admission"}
	got, _ := json.Marshal(res.StructuredContent)
	var gotMap map[string]interface{}
	_ = json.Unmarshal(got, &gotMap)
	if !reflect.DeepEqual(gotMap, want) {
		t.Fatalf("structuredContent is not the CLI object:\n got %s\nwant %s", got, timeoutObject)
	}
	if len(res.Content) != 1 || res.Content[0].Text != want["hint"] {
		t.Fatalf("text is not the CLI's hint: %+v", res.Content)
	}
}

func TestAskWaitCapturedRefusalIsToolError(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	refused := `{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","status":"refused","seat":"codex","error":{"code":"fence_violation","message":"denied by test"}}`
	recordingCLI(srv, func([]string) ([]byte, error) { return []byte(refused), cliExit(emuExitRefused) })
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "fence_violation") || !strings.Contains(res.Content[0].Text, "denied by test") {
		t.Fatalf("refusal = %+v", res)
	}
}

func TestAskWaitDigestFailureNamesRecoveryAndEngagement(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	const id = "eng_01m6vq5rb8qv646cmt1g839myg"
	digestFailed := `{"engagement_id":"` + id + `","status":"success","seat":"codex","digest_verified":false}`
	recordingCLI(srv, func([]string) ([]byte, error) { return []byte(digestFailed), cliExit(5) })
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "digest check") || !strings.Contains(res.Content[0].Text, id) || !strings.Contains(res.Content[0].Text, "peer_result id "+id+" metadata_only: true") || !strings.Contains(res.Content[0].Text, "seat=codex") {
		t.Fatalf("digest failure = %+v", res)
	}
}

func TestAskWaitExitSixWithoutReceiptIsError(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	recordingCLI(srv, func([]string) ([]byte, error) {
		return []byte(`{"error":{"code":"x","message":"not a receipt"}}`), cliExit(exitAskWaitTimeout)
	})
	if res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`); !res.IsError {
		t.Fatalf("exit 6 without a timeout object was presented as success: %+v", res)
	}
}

func TestStatusWaitRoutesThroughPeerWait(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	running := `{"rows":[{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","state":"running"}]}`
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return []byte(running), cliExit(exitAskWaitTimeout) })
	res := callTool(t, srv, "peer_status", `{"id":"eng_01m6vq5rb8qv646cmt1g839myg","wait_seconds":30}`)
	want := []string{"wait", "eng_01m6vq5rb8qv646cmt1g839myg", "--json", "--timeout", "30s"}
	if len(*calls) != 1 || !reflect.DeepEqual((*calls)[0], want) {
		t.Fatalf("argv=%q, want %q", *calls, want)
	}
	if res.IsError {
		t.Fatalf("peer wait running out is an answer (the status at the deadline): %+v", res)
	}
	if rows, _ := res.StructuredContent.(map[string]interface{})["rows"].([]interface{}); len(rows) != 1 {
		t.Fatalf("structuredContent is not the CLI's status object: %+v", res.StructuredContent)
	}
}

func TestStatusWaitNeedsOneID(t *testing.T) {
	for _, args := range []string{`{"wait_seconds":5}`, `{"id":"eng_01m6vq5rb8qv646cmt1g839myg","all":true,"wait_seconds":5}`, `{"id":"eng_01m6vq5rb8qv646cmt1g839myg","wait_seconds":0}`} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
		if res := callTool(t, srv, "peer_status", args); !res.IsError || len(*calls) != 0 {
			t.Errorf("%s: isError=%v calls=%d, want refused with none", args, res.IsError, len(*calls))
		}
	}
}

func TestTimedAskCancelBeforeClaimNeverStartsChild(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return []byte(timeoutObject), cliExit(exitAskWaitTimeout) })
	call := &inflightCall{cancel: func() {}, cancelled: true}
	ctx := context.WithValue(context.Background(), inflightKey{}, call)
	if res := srv.callTimedAsk(ctx, []string{"ask", "codex", "--detach", "--json", "--", "hi"}, 5); !res.IsError {
		t.Fatalf("a call cancelled before the claim was not refused: %+v", res)
	}
	if len(*calls) != 0 {
		t.Fatalf("a call cancelled before the claim started its CLI child: %q", *calls)
	}
}

func TestAskSeatIsCheckedBeforeTheCLI(t *testing.T) {
	for _, seat := range []string{"--brief-file=/etc/hosts", "codex,claude", "-", "Codex", "codex ", ""} {
		for _, detach := range []string{"false", "true"} {
			srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
			calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
			args, _ := json.Marshal(map[string]interface{}{"seat": seat, "request": "hi", "detach": detach == "true"})
			if res := callTool(t, srv, "peer_ask", string(args)); !res.IsError || len(*calls) != 0 {
				t.Errorf("seat %q detach=%s: isError=%v cli calls=%q, want refused with none", seat, detach, res.IsError, *calls)
			}
		}
	}
}

func TestAskSeatRegistryAndOpenWireSchema(t *testing.T) {
	if !reflect.DeepEqual(askSeatEnum, seats.Default().AskNames()) {
		t.Fatalf("peer_ask seat registry %v drifted from seat registry %v", askSeatEnum, seats.Default().AskNames())
	}
	if !reflect.DeepEqual(askSeatEnum, askseat.AskSeats) {
		t.Fatalf("peer_ask seat registry %v drifted from askseat.AskSeats %v", askSeatEnum, askseat.AskSeats)
	}
	props := peerAskTool.InputSchema.(map[string]interface{})["properties"].(map[string]interface{})
	voice := props["voices"].(map[string]interface{})["items"].(map[string]interface{})["properties"].(map[string]interface{})["seat"].(map[string]interface{})
	for name, schema := range map[string]map[string]interface{}{
		"seat":        props["seat"].(map[string]interface{}),
		"voices.seat": voice,
		"seats.items": props["seats"].(map[string]interface{})["items"].(map[string]interface{}),
	} {
		if schema["type"] != "string" || schema["pattern"] != seatNamePattern {
			t.Errorf("%s schema = %#v, want string pattern %q", name, schema, seatNamePattern)
		}
		if _, closed := schema["enum"]; closed {
			t.Errorf("%s schema must not enumerate registry seats: %#v", name, schema)
		}
	}
}

func TestAskOpenWireSchemaStillRejectsUnknownRegistrySeat(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
	res := callTool(t, srv, "peer_ask", `{"seat":"fourth-seat","request":"hi"}`)
	if !res.IsError || len(*calls) != 0 || !strings.Contains(res.Content[0].Text, strings.Join(askSeatEnum, ", ")) {
		t.Fatalf("unknown patterned seat bypassed registry validation: result=%+v calls=%q", res, *calls)
	}
}

func TestAskWaitWithDetachIsRefused(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
	if res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true,"wait_seconds":5}`); !res.IsError || len(*calls) != 0 {
		t.Fatalf("wait_seconds with detach: isError=%v calls=%d, want refused (the CLI rejects --timeout with --detach)", res.IsError, len(*calls))
	}
}

func TestAskWaitReadsBackTheMintedEngagement(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := a3CLI(srv, func(args []string) ([]byte, error) {
		return []byte(`{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","turn":0,"status":"success"}`), nil
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`)
	if len(*calls) != 2 || hasArg((*calls)[1], "--latest") || (*calls)[1][1] != "eng_01m6vq5rb8qv646cmt1g839myg" {
		t.Fatalf("calls=%q, want detach then a result read of the minted id", *calls)
	}
	if got, _ := res.StructuredContent.(map[string]interface{}); !reflect.DeepEqual(got["budget"], map[string]interface{}{"source": "admission"}) {
		t.Fatalf("answer lost the ask's admission custody: %+v", res.StructuredContent)
	}
}

func TestAskWaitReceiptWithoutIDOrHintIsError(t *testing.T) {
	for _, obj := range []string{
		`{"kind":"timeout","engagement_id":"","hint":"x","still_running":true}`,
		`{"kind":"timeout","engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","hint":"","still_running":true}`,
	} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		a3CLI(srv, func([]string) ([]byte, error) { return []byte(obj), cliExit(exitAskWaitTimeout) })
		if res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`); !res.IsError {
			t.Errorf("%s was presented as a receipt", obj)
		}
	}
}

func TestAskWaitReadBackFailureNamesTheEngagement(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	recordingCLI(srv, func(args []string) ([]byte, error) {
		if args[0] == "ask" {
			return []byte(`{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","turn":1,"status":"success","seat":"codex"}`), nil
		}
		return []byte(`{"error":{"code":"digest_mismatch","message":"stored answer failed its digest"}}`), cliExit(5)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "eng_01m6vq5rb8qv646cmt1g839myg") || !strings.Contains(res.Content[0].Text, "peer_result") {
		t.Fatalf("read-back failure = %+v", res)
	}
}

func TestAskWaitErrorWithIDNamesIt(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	recordingCLI(srv, func([]string) ([]byte, error) {
		return []byte(`{"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","error":{"code":"worker_spawn_failed","message":"could not start the worker"}}`), cliExit(5)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "eng_01m6vq5rb8qv646cmt1g839myg") {
		t.Fatalf("an error with an engagement id did not name it: %+v", res)
	}
}

func TestAskWaitAdmissionFailureKeepsDetachedFailureReceipt(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) {
		return []byte(`{"kind":"cli_error","budget":{"source":"admission","uncertain":false},"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","error":{"code":"worker_spawn_failed","message":"could not start the worker"}}`), cliExit(5)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`)
	if !res.IsError {
		t.Fatalf("a synchronous admitted launch failure must be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("synchronous admitted failure must preserve a structured receipt, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, askDeliveryFailed)
	if structured["engagement_id"] != "eng_01m6vq5rb8qv646cmt1g839myg" || structured["code"] != "worker_spawn_failed" || structured["budget_state"] != "recorded" {
		t.Fatalf("synchronous failure lost admitted receipt facts: %+v", structured)
	}
	if !strings.Contains(res.Content[0].Text, "never re-dispatch") {
		t.Fatalf("synchronous failure omitted no-redispatch recovery: %q", res.Content[0].Text)
	}
	if len(*calls) != 1 {
		t.Fatalf("synchronous admitted failure re-dispatched instead of returning its receipt: %q", *calls)
	}
}
