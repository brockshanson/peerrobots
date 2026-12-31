package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/findings"
)

const panelParent = "eng_01m7panelparent00000000000"

func panelObject(state string, running int) string {
	return fmt.Sprintf(`{"parent_engagement_id":%q,"verb":"ask","state":%q,"voices":[`+
		`{"voice":0,"persona":"Architect","engagement_id":"eng_01m7voice0000000000000000a","seat":"codex","status":"success","still_running":false,"admission":null,"result":{"response_text":"answer zero","fence":{"honor":[{"slat":"net","honor_reason":"unbuilt"}]}}},`+
		`{"voice":1,"persona":null,"engagement_id":"eng_01m7voice0000000000000000b","seat":"gemini","status":"running","still_running":true,"admission":null,"result":null}],`+
		`"context":null,"answer_format":null,"total":{"voices":2,"answered":1,"running":%d,"failed":0,"tokens":{"input":10,"output":2,"thinking":null,"cache_read":null,"cache_write":null,"complete":true},"cost_micros":null,"cost_reported_voices":0,"cost_basis":"none"},"warnings":[],"hint":"peer result %s reads the panel again."}`,
		panelParent, state, running, panelParent)
}

func panelCLI(t *testing.T, srv *Server, wait func(ctx context.Context) error) *[][]string {
	t.Helper()
	var mu sync.Mutex
	var calls [][]string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		mu.Lock()
		calls = append(calls, append([]string(nil), args...))
		mu.Unlock()
		switch {
		case args[0] == "ask" && args[1] == "kill":
			return []byte(`{"kind":"ask_kill"}`), nil, nil
		case args[0] == "ask":
			return []byte(panelObject("running", 2)), nil, nil
		case args[0] == "wait":
			return []byte(`{"rows":[]}`), nil, wait(ctx)
		case args[0] == "result":
			return []byte(panelObject("running", 1)), nil, nil
		}
		return nil, nil, fmt.Errorf("unexpected argv %q", args)
	}
	return &calls
}

func TestPanelArgvAndComposition(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := panelCLI(t, srv, func(context.Context) error { return cliExit(exitAskWaitTimeout) })
	res := callTool(t, srv, "peer_ask", `{"voices":[{"seat":"codex","persona":"Architect"},{"seat":"gemini"}],"request":"which design?","wait_seconds":5}`)
	if res.IsError {
		t.Fatalf("panel = %+v", res)
	}
	wantDetach := []string{"ask", "--voice", "codex:Architect", "--voice", "gemini", "--detach", "--json", "--", "which design?"}
	if len(*calls) != 3 || !reflect.DeepEqual((*calls)[0], wantDetach) || (*calls)[1][0] != "wait" || (*calls)[1][1] != panelParent || !reflect.DeepEqual((*calls)[2], []string{"result", panelParent, "--json"}) {
		t.Fatalf("calls = %q", *calls)
	}
	var want map[string]interface{}
	_ = json.Unmarshal([]byte(panelObject("running", 1)), &want)
	got, _ := json.Marshal(res.StructuredContent)
	var back map[string]interface{}
	_ = json.Unmarshal(got, &back)
	if !reflect.DeepEqual(back, want) {
		t.Fatalf("structuredContent is not the CLI panel object: %s", got)
	}
	text := res.Content[0].Text
	for _, s := range []string{"[0] codex · Architect · success", "answer zero", "[1] gemini · running", "not enforced on net (unbuilt)", "Total: 1 answered, 1 running"} {
		if !strings.Contains(text, s) {
			t.Errorf("panel text lacks %q:\n%s", s, text)
		}
	}
}

// Only a parent id can produce panel-shaped CLI JSON; members return their own answers.
func TestPanelReplayKeepsCLIOnlyMaterialOutOfMCP(t *testing.T) {
	id := panelParent
	for _, extra := range []string{`"synthesis":{"status":"success"}`, `"voices":[{"origin":"external_file","external_text":"private"}]`} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		var gotArgs []string
		srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
			gotArgs = append([]string(nil), args...)
			return []byte(fmt.Sprintf(`{"parent_engagement_id":%q,%s}`, panelParent, extra)), nil, nil
		}
		res := callTool(t, srv, "peer_result", fmt.Sprintf(`{"id":%q}`, id))
		if !res.IsError || res.StructuredContent != nil || !strings.Contains(res.Content[0].Text, "peer result "+panelParent) {
			t.Fatalf("id=%s: expected a CLI redirect, got %+v", id, res)
		}
		if len(gotArgs) < 3 || gotArgs[2] != id {
			t.Fatalf("id=%s: CLI was not invoked with the requested id: %q", id, gotArgs)
		}
	}
}

func TestPanelResultReachableFromFreshSession(t *testing.T) {
	id := panelParent
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var gotArgs []string
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		gotArgs = append([]string(nil), args...)
		if args[0] != "result" {
			return nil, nil, fmt.Errorf("unexpected argv %q", args)
		}
		return []byte(panelObject("idle", 0)), nil, nil
	}
	res := callTool(t, srv, "peer_result", fmt.Sprintf(`{"id":%q}`, id))
	if res.IsError {
		t.Fatalf("id=%s: panel unreachable from a fresh session: %+v", id, res)
	}
	if len(gotArgs) < 3 || gotArgs[2] != id {
		t.Fatalf("id=%s: CLI was not invoked with the requested id: %q", id, gotArgs)
	}
	if res.StructuredContent == nil || res.StructuredContent.(map[string]interface{})["parent_engagement_id"] != panelParent {
		t.Fatalf("id=%s: response was not panel-shaped: %+v", id, res)
	}
	if !strings.Contains(res.Content[0].Text, "Panel "+panelParent) {
		t.Fatalf("id=%s: panel text missing: %s", id, res.Content[0].Text)
	}
}

func TestPanelMetadataOverviewIsBoundedAndMakesOneBodyFreeRequest(t *testing.T) {
	const parent = "eng_overview_parent"
	payload := overviewFixtureWire(t, parent, 64)
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := 0
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		calls++
		if !reflect.DeepEqual(args, []string{"result", "--json", parent, "--overview"}) {
			t.Fatalf("overview argv = %q", args)
		}
		return payload, nil, nil
	}
	res := callTool(t, srv, "peer_result", `{"id":"`+parent+`","overview":true}`)
	if res.IsError || calls != 1 {
		t.Fatalf("overview call=%d result=%+v", calls, res)
	}
	wire, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	const maxSerializedOverviewBytes = 24 * 1024
	t.Logf("64 voices, complete tool result: %d bytes", len(wire))
	if len(wire) > maxSerializedOverviewBytes || strings.Contains(string(wire), "response_text") || strings.Contains(string(wire), "blob_path") {
		t.Fatalf("64-voice overview is not bounded metadata: bytes=%d limit=%d", len(wire), maxSerializedOverviewBytes)
	}
	structured, _ := res.StructuredContent.(map[string]interface{})
	if structured["kind"] != "metadata_overview" || len(structured["slots"].([]interface{})) != 64 || !strings.Contains(res.Content[0].Text, "No response bodies were opened") {
		t.Fatalf("overview wire/text lost the body-free panel contract: %+v", res)
	}
}

func TestPanelShapedResultWithNonZeroExitStaysAnError(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		return []byte(panelObject("idle", 0)), []byte("peer: result: read failed"), cliExit(1)
	}
	res := callTool(t, srv, "peer_result", fmt.Sprintf(`{"id":%q}`, panelParent))
	if !res.IsError {
		t.Fatalf("a non-zero exit with panel-shaped stdout must stay an MCP error, got %+v", res)
	}
	if res.StructuredContent != nil {
		t.Fatalf("an errored call must not hand back structured panel content: %+v", res)
	}
}

func TestPanelDiscriminatorIgnoredWhenFindingsExemptsANonZeroExit(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		doc := fmt.Sprintf(`{"schema":%q,"schema_version":"1.0.0","engagement_id":"eng_one","turn":1,"status":"unparseable","error":"no fenced json block in the answer","response":{"sha256":"%s","bytes":1},"findings":null,"parent_engagement_id":%q}`,
			findings.Schema, strings.Repeat("0", 64), panelParent)
		return []byte(doc), nil, cliExit(5)
	}
	res := callTool(t, srv, "peer_result", fmt.Sprintf(`{"id":%q,"findings":true}`, panelParent))
	if res.IsError {
		t.Fatalf("a findings read with a recorded unparseable status must not become an MCP error: %+v", res)
	}
	structured, _ := res.StructuredContent.(map[string]interface{})
	if structured == nil || structured["schema"] != findings.Schema || structured["voices"] != nil {
		t.Fatalf("findings payload must render as findings, not be swallowed into a panel: %+v", res)
	}
	if strings.Contains(res.Content[0].Text, "Panel "+panelParent) {
		t.Fatalf("a non-zero findings exit leaked into panel rendering: %s", res.Content[0].Text)
	}
}

func TestPanelDiscriminatorIgnoredWhenMetadataOnlyRecordsAFailure(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		doc := fmt.Sprintf(`{"engagement_id":"eng_one","status":"error","turn":1,"parent_engagement_id":%q}`, panelParent)
		return []byte(doc), nil, cliExit(emuExitProviderFailed)
	}
	res := callTool(t, srv, "peer_result", fmt.Sprintf(`{"id":%q,"metadata_only":true}`, panelParent))
	if res.IsError {
		t.Fatalf("a metadata-only read of a recorded provider failure must not become an MCP error: %+v", res)
	}
	structured, _ := res.StructuredContent.(map[string]interface{})
	if structured == nil || structured["voices"] != nil {
		t.Fatalf("recorded-failure metadata must not be swallowed into a panel: %+v", res)
	}
	if strings.Contains(res.Content[0].Text, "Panel "+panelParent) {
		t.Fatalf("a non-zero metadata-only exit leaked into panel rendering: %s", res.Content[0].Text)
	}
}

func TestPanelSeatsShorthandAndDetach(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := panelCLI(t, srv, func(context.Context) error { return nil })
	res := callTool(t, srv, "peer_ask", `{"seats":["codex","claude"],"request":"hi","detach":true}`)
	if res.IsError || len(*calls) != 1 || !reflect.DeepEqual((*calls)[0][:5], []string{"ask", "--voice", "codex", "--voice", "claude"}) {
		t.Fatalf("detached seats panel: res=%+v calls=%q", res, *calls)
	}
}

func TestPanelAdmissionFailureReturnsAnIDBearingReceipt(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var calls [][]string
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return []byte(panelObject("running", 1)), []byte("worker launch failed after the panel was admitted"), cliExit(5)
	}

	res := callTool(t, srv, "peer_ask", `{"seats":["codex","gemini"],"request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("an admitted panel launch failure was presented as success: %+v", res)
	}
	receipt, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("panel admission failure must return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, receipt, askDeliveryFailed)
	if receipt["engagement_id"] != panelParent || receipt["parent_engagement_id"] != panelParent {
		t.Fatalf("panel admission failure lost its parent id: %+v", receipt)
	}
	panel, ok := receipt["panel"].(map[string]interface{})
	if !ok || panel["parent_engagement_id"] != panelParent || panel["state"] != "running" {
		t.Fatalf("panel admission failure discarded its CLI panel payload: %+v", receipt)
	}
	if !strings.Contains(res.Content[0].Text, "worker launch failed") || !strings.Contains(res.Content[0].Text, "never re-dispatch") {
		t.Fatalf("panel admission failure did not preserve error and recovery text: %q", res.Content[0].Text)
	}
	if len(calls) != 1 {
		t.Fatalf("panel admission failure re-dispatched instead of returning its receipt: %q", calls)
	}
}

func TestPanelArgumentsAreCheckedBeforeTheCLI(t *testing.T) {
	project := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, args, refusal string
	}{
		{"mixed forms", `{"seat":"codex","seats":["codex","gemini"],"request":"hi"}`, `exactly one of "seat", "seats" or "voices"`},
		{"one voice", `{"voices":[{"seat":"codex"}],"request":"hi"}`, "a panel takes 2 to 64 voices, got 1"},
		{"invalid voice seat", `{"voices":[{"seat":"codex"},{"seat":"--brief-file=/etc/hosts"}],"request":"hi"}`, "voice 1: seat must be one of"},
		{"duplicate voice", `{"voices":[{"seat":"codex","persona":"a"},{"seat":"codex","persona":"a"}],"request":"hi"}`, `voice 1 repeats agent "codex" with the same persona`},
		{"multiline persona", `{"voices":[{"seat":"codex","persona":"two\nlines"},{"seat":"gemini"}],"request":"hi"}`, "voice 0: persona must be one line"},
		{"context outside project", `{"seats":["codex","gemini"],"request":"hi","context":` + fmt.Sprintf("%q", outside) + `}`, "context refused"},
		{"missing form", `{"request":"hi"}`, `exactly one of "seat", "seats" or "voices"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
			srv.cfg.AllowWorkdirs = []string{project}
			srv.allow = srv.canonicalAllowlist()
			calls := recordingCLI(srv, func([]string) ([]byte, error) { return nil, nil })
			res := callTool(t, srv, "peer_ask", tc.args)
			if !res.IsError || len(*calls) != 0 {
				t.Fatalf("isError=%v calls=%q, want refused with none", res.IsError, *calls)
			}
			if !strings.Contains(res.Content[0].Text, tc.refusal) {
				t.Fatalf("refusal = %q, want it to contain %q", res.Content[0].Text, tc.refusal)
			}
		})
	}
}

func TestPanelCancelKillsEveryVoice(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	entered := make(chan struct{}, 1)
	calls := panelCLI(t, srv, func(ctx context.Context) error {
		entered <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	})
	p := startPipeServer(t, srv)
	p.send(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seats":["codex","gemini"],"request":"hi"}}}`)
	<-entered
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	p.closeAndWait(t)
	var killed []string
	for _, c := range *calls {
		if c[0] == "ask" && c[1] == "kill" {
			killed = append(killed, c[2])
		}
	}
	slices.Sort(killed)
	if !reflect.DeepEqual(killed, []string{"eng_01m7voice0000000000000000a", "eng_01m7voice0000000000000000b"}) {
		t.Fatalf("killed %q, want both voices", killed)
	}
	if p.answered("1") {
		t.Fatal("a cancelled panel was answered")
	}
}

func TestASavedPanelIsShownWhateverItsVoicesDid(t *testing.T) {
	for code, isError := range map[int]bool{exitAskWaitTimeout: false, exitCLIRefused: true, exitCLIProviderFailed: true} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		running := 0
		if !isError {
			running = 2
		}
		srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
			return []byte(fmt.Sprintf(`{"parent_engagement_id":%q,"voices":[{"voice":0,"origin":"provider","result":{"error":{"message":"why it stopped"}}}],"total":{"answered":0,"running":%d,"failed":1}}`, panelParent, running)), nil, cliExit(code)
		}
		res := callTool(t, srv, "peer_result", fmt.Sprintf(`{"id":%q}`, panelParent))
		if res.IsError != isError || res.StructuredContent == nil || !strings.Contains(res.Content[0].Text, "why it stopped") {
			t.Errorf("exit %d: %+v", code, res)
		}
		for _, only := range []string{"findings", "metadata_only"} {
			if res := callTool(t, srv, "peer_result", fmt.Sprintf(`{"id":%q,%q:true}`, panelParent, only)); strings.Contains(res.Content[0].Text, "Panel ") {
				t.Errorf("exit %d, %s: %+v", code, only, res)
			}
		}
	}
}

func TestAPanelsAnswersAreMarkedAsUntrusted(t *testing.T) {
	text := panelText(map[string]interface{}{"voices": []interface{}{map[string]interface{}{"voice": 1.0, "seat": "codex", "status": "success", "text": "first"}}}, 10000)
	if head, _, _ := strings.Cut(text, "codex"); strings.Count(head, TrustLabelProviderAuthored) != 1 {
		t.Errorf("%s", text)
	}
}
