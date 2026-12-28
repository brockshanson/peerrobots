package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/mcpinspector"
)

func inspectorServer(t *testing.T, experimental string) *Server {
	t.Helper()
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(k string) string {
		if k == experimentalEnv {
			return experimental
		}
		return ""
	}
	return srv
}

func initializeWith(t *testing.T, srv *Server, apps bool) map[string]interface{} {
	t.Helper()
	params := `{"protocolVersion":"2025-06-18","capabilities":{}}`
	if apps {
		params = `{"protocolVersion":"2025-06-18","capabilities":{"extensions":{"` + mcpinspector.Extension + `":{"mimeTypes":["` + mcpinspector.MIMEType + `"]}}}}`
	}
	res, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "initialize", Params: json.RawMessage(params)}, eraLegacy)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	return res.(map[string]interface{})["capabilities"].(map[string]interface{})
}

func readUI(srv *Server) *rpcError {
	_, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "resources/read", Params: json.RawMessage(`{"uri":"` + mcpinspector.ResourceURI + `"}`)}, eraLegacy)
	return rpcErr
}

func TestInspectorIsHiddenByDefault(t *testing.T) {
	srv := inspectorServer(t, "")
	caps := initializeWith(t, srv, true)
	if _, has := caps["extensions"]; has {
		t.Fatalf("default server declares extensions: %v", caps)
	}
	disc, _ := srv.discover(eraModern)
	if _, has := disc.(map[string]interface{})["capabilities"].(map[string]interface{})["extensions"]; has {
		t.Fatal("default server/discover declares extensions")
	}
	names := listedTools(t, srv)
	if hasTool(names, peerInspectTool.Name) || hasTool(names, peerInspectorReadTool.Name) {
		t.Fatalf("default server lists inspector tools: %v", names)
	}
	if readUI(srv) == nil {
		t.Fatal("default server served the inspector UI")
	}
	if r := srv.callInspect(context.Background(), json.RawMessage(`{"id":"eng_0123456789abcdefghjkmnpqr"}`)); !r.IsError {
		t.Fatal("default server answered peer_inspect")
	}
}

func TestInspectorWithoutAppsIsTextOnly(t *testing.T) {
	srv := inspectorServer(t, "1")
	initializeWith(t, srv, false)
	names := listedTools(t, srv)
	if !hasTool(names, peerInspectTool.Name) || hasTool(names, peerInspectorReadTool.Name) {
		t.Fatalf("tools %v", names)
	}
	if readUI(srv) == nil {
		t.Fatal("UI served without negotiated Apps")
	}
	if _, rpcErr := srv.callInspectorRead(context.Background(), json.RawMessage(`{"operation":"status","id":"eng_0123456789abcdefghjkmnpqr"}`), false); rpcErr == nil {
		t.Fatal("callback answered without negotiated Apps")
	}
}

func TestInspectorWithAppsReadsOnlyStatusAndResultObjects(t *testing.T) {
	srv := inspectorServer(t, "1")
	caps := initializeWith(t, srv, true)
	if _, has := caps["extensions"].(map[string]interface{})[mcpinspector.Extension]; !has {
		t.Fatalf("experimental server does not declare the ui extension: %v", caps)
	}
	names := listedTools(t, srv)
	if !hasTool(names, peerInspectTool.Name) || !hasTool(names, peerInspectorReadTool.Name) {
		t.Fatalf("tools %v", names)
	}
	if rpcErr := readUI(srv); rpcErr != nil {
		t.Fatalf("UI not served with Apps: %s", rpcErr.Message)
	}
	id := "eng_0123456789abcdefghjkmnpqr"
	var got []string
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		got = args
		if args[0] == "status" {
			return []byte(`{"rows":[],"status_version":"v1:x"}`), nil, nil
		}
		return []byte(`{"engagement_id":"` + id + `","turn":2,"seat":"codex","status":"success","response_text":"x","warnings":[],"model":{},"receipt":{"answerer":"OpenAI Codex; account: unknown; plan: unknown","record_location":"This chat (if any), plus a local copy on this computer.","allowance":"Codex limits or API usage; not your ChatGPT chat allowance."}}`), nil, nil
	}
	for raw, want := range map[string][]string{
		`{"operation":"status","id":"` + id + `"}`: {"status", "--json", id},
		`{"operation":"result","id":"` + id + `","turn":2,"offset":5,"max_bytes":10,"expected_sha256":"` + strings.Repeat("a", 64) + `"}`: {"result", "--json", id, "--turn", "2", "--max-bytes", "10", "--offset", "5", "--expected-sha256", strings.Repeat("a", 64)},
	} {
		got = nil
		r, rpcErr := srv.callInspectorRead(context.Background(), json.RawMessage(raw), true)
		if rpcErr != nil || r.IsError || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s -> %q (%v %+v), want %q", raw, got, rpcErr, r, want)
		}
	}
	for _, bad := range []string{
		`{"operation":"steer","id":"` + id + `"}`,
		`{"operation":"status","id":"` + id + `","turn":1}`,
		`{"operation":"result","id":"` + id + `"}`,
		`{"operation":"status","id":"not-an-id"}`,
	} {
		got = nil
		if r, _ := srv.callInspectorRead(context.Background(), json.RawMessage(bad), true); !r.IsError || got != nil {
			t.Fatalf("%s reached the CLI or succeeded: %q", bad, got)
		}
	}
}
