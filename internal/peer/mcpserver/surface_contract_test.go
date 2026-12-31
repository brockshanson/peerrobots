package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
)

func TestToolsListGolden(t *testing.T) {
	srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, out, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	actual, err := json.MarshalIndent(responses[0]["result"], "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	goldenPath := filepath.Join("testdata", "tools-list.json")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, append(actual, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	expected, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(actual)) != strings.TrimSpace(string(expected)) {
		t.Fatalf("tools/list contract drift:\n%s", actual)
	}
	var walk func(interface{}, bool)
	walk = func(v interface{}, properties bool) {
		switch x := v.(type) {
		case map[string]interface{}:
			for k, v := range x {
				if k == "description" && !properties {
					if text, ok := v.(string); !ok {
						t.Errorf("public description has type %T, want string", v)
					} else if strings.Contains(text, "PeerRobots-") {
						t.Errorf("public description leaks tracker id: %s", text)
					}
				}
				walk(v, k == "properties")
			}
		case []interface{}:
			for _, v := range x {
				walk(v, false)
			}
		}
	}
	walk(responses[0]["result"], false)
}

func TestServerInfoUsesBuildVersion(t *testing.T) {
	before := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = before })
	buildinfo.Version = "v9.8.7"
	srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, out, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	info := responses[0]["result"].(map[string]interface{})["serverInfo"].(map[string]interface{})
	if info["version"] != "v9.8.7" {
		t.Fatalf("server version ignores compiled stamp: %v", info)
	}
}

func TestToolPresentationMetadataIsOnTheWire(t *testing.T) {
	srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(key string) string {
		if key == experimentalEnv {
			return "1"
		}
		return ""
	}
	srv.cfg.HireAvailable = func() bool { return true }
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		return []byte(presentationStatusJSON), nil, nil
	}
	responses := runLines(t, srv, out,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"extensions":{"io.modelcontextprotocol/ui":{"mimeTypes":["text/html;profile=mcp-app"]}}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"peer_status","arguments":{},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
	)
	info := responses[0]["result"].(map[string]interface{})["serverInfo"].(map[string]interface{})
	if info["title"] != "PeerRobots" || info["description"] != "Ask and coordinate bounded work by other agents." {
		t.Fatalf("serverInfo presentation = %#v", info)
	}
	if _, hasWebsite := info["websiteUrl"]; hasWebsite {
		t.Fatalf("serverInfo websiteUrl must stay absent until its public remote is ruled: %#v", info)
	}
	icons, ok := info["icons"].([]interface{})
	if !ok || len(icons) != 1 {
		t.Fatalf("serverInfo icons = %#v", info["icons"])
	}
	icon, ok := icons[0].(map[string]interface{})
	src, srcOK := icon["src"].(string)
	if !ok || !srcOK || icon["mimeType"] != "image/svg+xml" || !strings.HasPrefix(src, "data:image/svg+xml,") {
		t.Fatalf("serverInfo icon = %#v", icons[0])
	}
	discoveredInfo, ok := responses[2]["result"].(map[string]interface{})["serverInfo"].(map[string]interface{})
	if !ok || !reflect.DeepEqual(discoveredInfo, info) {
		t.Fatalf("server/discover presentation = %#v, want %#v", responses[2]["result"], info)
	}

	want := map[string]struct {
		title                                        string
		destructive, idempotent, requiresInteraction bool
	}{
		"peer_ask":            {title: "Ask a peer or a panel", destructive: false, idempotent: false},
		"peer_status":         {title: "Check peer status", destructive: false, idempotent: true},
		"peer_result":         {title: "Read a peer or panel answer", destructive: false, idempotent: true},
		"peer_steer":          {title: "Steer an agent", destructive: false, idempotent: false},
		"peer_ack":            {title: "Mark a reviewed turn as seen", destructive: false, idempotent: true},
		"peer_judge":          {title: "Check a peer's answer", destructive: false, idempotent: false},
		"peer_access":         {title: "See what an agent may do", destructive: false, idempotent: true},
		"peer_doctor":         {title: "Check peer setup", destructive: false, idempotent: true},
		"peer_hire":           {title: "Hire an agent", destructive: false, idempotent: false, requiresInteraction: true},
		"peer_hire_review":    {title: "Review hired work", destructive: false, idempotent: true},
		"peer_inspect":        {title: "Inspect a peer engagement", destructive: false, idempotent: true},
		"peer_inspector_read": {title: "Read peer inspector data", destructive: false, idempotent: true},
	}
	tools := responses[1]["result"].(map[string]interface{})["tools"].([]interface{})
	if len(tools) != len(want) {
		t.Fatalf("advertised %d tools, want %d: %#v", len(tools), len(want), tools)
	}
	for _, raw := range tools {
		tool := raw.(map[string]interface{})
		name := tool["name"].(string)
		expected, known := want[name]
		if !known {
			t.Fatalf("unexpected tool %q", name)
		}
		title, titleOK := tool["title"].(string)
		if !titleOK || title == "" {
			t.Errorf("%s title = %#v, want a non-empty title", name, tool["title"])
		} else if title != expected.title {
			t.Errorf("%s title = %q, want %q", name, title, expected.title)
		}
		annotations, ok := tool["annotations"].(map[string]interface{})
		if !ok {
			t.Errorf("%s annotations = %#v", name, tool["annotations"])
			continue
		}
		for key, expectedValue := range map[string]bool{
			"destructiveHint": expected.destructive,
			"idempotentHint":  expected.idempotent,
		} {
			actual, explicit := annotations[key]
			if !explicit || actual != expectedValue {
				t.Errorf("%s %s = %#v (explicit=%t), want %t", name, key, actual, explicit, expectedValue)
			}
		}
		if expected.requiresInteraction {
			meta, ok := tool["_meta"].(map[string]interface{})
			if !ok || meta["anthropic/requiresUserInteraction"] != true {
				t.Errorf("%s _meta = %#v, want anthropic/requiresUserInteraction=true", name, tool["_meta"])
			}
		} else if rawMeta, present := tool["_meta"]; present {
			meta, ok := rawMeta.(map[string]interface{})
			if !ok {
				t.Errorf("%s _meta = %#v, want an object without anthropic/requiresUserInteraction", name, rawMeta)
			} else if _, requiresInteraction := meta["anthropic/requiresUserInteraction"]; requiresInteraction {
				t.Errorf("%s _meta leaks anthropic/requiresUserInteraction: %#v", name, meta)
			}
		}
	}
	callResult := responses[3]["result"].(map[string]interface{})
	if callResult["resultType"] != resultTypeComplete {
		t.Fatalf("modern tools/call resultType = %#v, want %q", callResult["resultType"], resultTypeComplete)
	}
	meta, ok := callResult["_meta"].(map[string]interface{})
	if !ok {
		t.Fatalf("modern tools/call _meta = %#v", callResult["_meta"])
	}
	identity, ok := meta[metaServerInfo].(map[string]interface{})
	if !ok {
		t.Fatalf("modern tools/call serverInfo = %#v", meta[metaServerInfo])
	}
	if _, hasIcons := identity["icons"]; hasIcons {
		t.Errorf("modern tools/call serverInfo must not repeat icons: %#v", identity)
	}
}

func TestReadToolsReuseCLIAndPreserveErrors(t *testing.T) {
	for _, tt := range []struct {
		name, args string
		want       []string
		fail       bool
	}{
		{"peer_status", `{}`, []string{"status", "--json"}, false},
		{"peer_status", `{"id":"eng_one","all":true}`, []string{"status", "--json", "--all", "eng_one"}, false},
		{"peer_result", `{"id":"eng_one"}`, []string{"result", "--json", "eng_one", "--max-bytes", "<page>"}, false},
		{"peer_result", `{"latest":true}`, []string{"result", "--json", "--latest", "--max-bytes", "<page>"}, false},
		{"peer_result", `{"id":"eng_broken"}`, []string{"result", "--json", "eng_broken", "--max-bytes", "<page>"}, true},
		{"peer_result", `{"id":"eng_one","metadata_only":true}`, []string{"result", "--json", "eng_one", "--metadata-only"}, false},
		{"peer_result", `{"id":"eng_one","turn":2,"offset":10,"max_bytes":4,"expected_sha256":"` + strings.Repeat("a", 64) + `"}`, []string{"result", "--json", "eng_one", "--turn", "2", "--max-bytes", "4", "--offset", "10", "--expected-sha256", strings.Repeat("a", 64)}, false},
		{"peer_status", `{"limit":5,"cursor":"c1","if_version":"v1:x"}`, []string{"status", "--json", "--if-version", "v1:x", "--limit", "5", "--cursor", "c1"}, false},
		{"peer_steer", `{"id":"eng_one","message":"try again"}`, []string{"nudge", "--json", "eng_one", "--", "try again"}, false},
		{"peer_doctor", `{}`, []string{"doctor", "--json"}, false},
	} {
		t.Run(tt.name+tt.args, func(t *testing.T) {
			srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
			called := false
			srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
				called = true
				want := append([]string(nil), tt.want...)
				for i := range want {
					if want[i] == "<page>" {
						want[i] = strconv.Itoa(srv.resultPageBytes())
					}
				}
				if !reflect.DeepEqual(args, want) {
					t.Fatalf("CLI argv=%q want=%q", args, want)
				}
				var err error
				if tt.fail {
					err = errors.New("exit status 5")
					return []byte(`{"kind":"cli_error","error":{"code":"transaction_failed","message":"result unavailable"}}`), []byte("raw-provider warning"), err
				}
				if tt.name == peerStatusTool.Name {
					return []byte(presentationStatusJSON), []byte("raw-provider warning"), nil
				}
				return []byte(presentationResultJSON), []byte("raw-provider warning"), nil
			}
			result := srv.callCLITool(context.Background(), tt.name, json.RawMessage(tt.args))
			if !called || result.IsError != tt.fail {
				t.Fatalf("read failure semantics lost: called=%v result=%+v", called, result)
			}
			data, _ := json.Marshal(result)
			if strings.Contains(string(data), "raw-provider warning") {
				t.Fatalf("CLI diagnostics leaked into readable MCP content: %s", data)
			}
			if tt.fail {
				if !strings.HasPrefix(result.Content[0].Text, "peer_result: result unavailable") {
					t.Fatalf("error is not actionable: %s", result.Content[0].Text)
				}
			} else if result.StructuredContent == nil {
				t.Fatalf("successful read omitted structuredContent: %s", data)
			}
		})
	}
}

func TestReadToolsRejectWriteOrAmbiguousArguments(t *testing.T) {
	for _, tt := range []struct{ name, args string }{
		{"peer_result", `{}`}, {"peer_result", `{"id":"eng_one","latest":true}`}, {"peer_result", `{"latest":true,"ack":true}`}, {"peer_status", `{"latest":true}`}, {"peer_result", `{"id":"--help"}`},
	} {
		t.Run(tt.name+tt.args, func(t *testing.T) {
			srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
			srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
				t.Fatal("invalid arguments crossed CLI boundary")
				return nil, nil, nil
			}
			if !srv.callCLITool(context.Background(), tt.name, json.RawMessage(tt.args)).IsError {
				t.Fatal("invalid read arguments admitted")
			}
		})
	}
}

func TestDetachedAskUsesDurableCLIWorker(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	called := false
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		called = true
		want := []string{"ask", "codex", "--detach", "--json", "--model", "fixture", "--", "--literal request"}
		if !reflect.DeepEqual(args, want) {
			t.Fatalf("detach did not use CLI worker: %q", args)
		}
		return []byte(`{"engagement_id":"eng_durable"}`), nil, nil
	}
	result, err := srv.callPeerAsk(context.Background(), json.RawMessage(`{"seat":"codex","request":"--literal request","model":"fixture","detach":true}`), "")
	if err != nil || result.IsError || !called || !strings.Contains(result.Content[0].Text, "eng_durable") {
		t.Fatalf("detach receipt lost: %+v %v", result, err)
	}
}

func TestCLIResultTruncationIsExplicit(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(string) string { return "500" }
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		out, err := json.Marshal(map[string]interface{}{
			"engagement_id": "eng_one",
			"seat":          "codex",
			"model":         map[string]interface{}{"observed": "fixture"},
			"response_text": strings.Repeat("body", 2000),
			"receipt": map[string]string{
				"answerer": "OpenAI Codex; account: unknown; plan: unknown", "record_location": "This chat (if any), plus a local copy on this computer.", "allowance": "Codex limits or API usage; not your ChatGPT chat allowance.",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out, nil, nil
	}
	result := srv.callCLITool(context.Background(), "peer_result", json.RawMessage(`{"latest":true}`))
	text := ""
	for _, b := range result.Content {
		text += b.Text
	}
	if !strings.HasPrefix(text, "body") || !strings.Contains(text, "RESPONSE TRUNCATED") || !strings.Contains(text, "peer_result structuredContent") || len(text) > 1500 {
		t.Fatalf("unannounced or oversized output: %d bytes %q", len(text), text)
	}
}

func TestAckToolRequiresOneTurnAndReportsChange(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := 0
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if args[0] == "status" {
			return []byte(`{"rows":[]}`), nil, nil
		}
		calls++
		if !reflect.DeepEqual(args, []string{"ack", attnEngA, "--turn", "1", "--json"}) {
			t.Fatalf("unbound ack: %v", args)
		}
		return nil, []byte("peer ack: job changed from turn 1 to turn 2"), errors.New("exit status 5")
	}
	for _, args := range []string{`{}`, `{"turn":1}`, `{"id":"--all","turn":1}`, `{"id":"eng_a"}`, `{"id":"eng_a","turn":null}`, `{"id":"eng_a","turn":-1}`, `{"id":"eng_a","turn":1,"all":true}`} {
		if _, err := srv.cliArgv("peer_ack", json.RawMessage(args)); err == nil {
			t.Errorf("peer_ack accepted %s", args)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid requests made %d calls", calls)
	}
	res := callTool(t, srv, "peer_ack", `{"id":"`+attnEngA+`","turn":1}`)
	if !res.IsError || len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, "job changed") || calls != 1 {
		t.Fatalf("ack: %+v, calls=%d", res, calls)
	}
}
