package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestPromptsListReturnsTheAskAndPanelPrompts(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	res, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "prompts/list"}, eraLegacy)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	prompts := res.(map[string]interface{})["prompts"].([]prompt)
	var names []string
	for _, p := range prompts {
		names = append(names, p.Name)
	}
	if !reflect.DeepEqual(names, []string{"ask", "panel"}) {
		t.Fatalf("prompts = %v", names)
	}
	modern, _ := srv.dispatch(context.Background(), rpcRequest{Method: "prompts/list"}, eraModern)
	if modern.(map[string]interface{})["cacheScope"] != cacheScopePublic {
		t.Fatalf("modern prompts/list is not cacheable: %v", modern)
	}
	caps := srv.serverCapabilities()
	if _, ok := caps["prompts"]; !ok {
		t.Fatal("prompts capability not declared")
	}
}

func TestPromptsGetBuildsValidAskArguments(t *testing.T) {
	cases := []struct{ params, want string }{
		{`{"name":"ask","arguments":{"seat":"gemini","question":"is this right?"}}`, `{"request":"is this right?","seat":"gemini"}`},
		{`{"name":"panel","arguments":{"seats":"codex, codex,claude","personas":"Architect|Reviewer|Host lead","question":"which?"}}`, `{"request":"which?","voices":[{"persona":"Architect","seat":"codex"},{"persona":"Reviewer","seat":"codex"},{"persona":"Host lead","seat":"claude"}]}`},
	}
	for _, c := range cases {
		res, rpcErr := promptsGet(json.RawMessage(c.params))
		if rpcErr != nil {
			t.Fatalf("%s: %s", c.params, rpcErr.Message)
		}
		text := res.(map[string]interface{})["messages"].([]interface{})[0].(map[string]interface{})["content"].(map[string]interface{})["text"].(string)
		start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
		var got, want map[string]interface{}
		if err := json.Unmarshal([]byte(text[start:end+1]), &got); err != nil {
			t.Fatalf("%s: prompt arguments are not JSON: %v\n%s", c.params, err, text)
		}
		_ = json.Unmarshal([]byte(c.want), &want)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: arguments = %v, want %v", c.params, got, want)
		}
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		calls := recordingCLI(srv, func([]string) ([]byte, error) { return []byte(`{}`), nil })
		raw, _ := json.Marshal(got)
		callTool(t, srv, "peer_ask", string(raw))
		if len(*calls) == 0 || (*calls)[0][0] != "ask" {
			t.Fatalf("%s: peer_ask refused the prompt's own arguments", c.params)
		}
	}
	for _, bad := range []string{
		`{"name":"ask","arguments":{"seat":"--brief-file=/x","question":"q"}}`,
		`{"name":"ask","arguments":{"seat":"codex"}}`,
		`{"name":"panel","arguments":{"seats":"codex","question":"q"}}`,
		`{"name":"panel","arguments":{"seats":"codex,gemini","personas":"only one","question":"q"}}`,
		`{"name":"nope","arguments":{}}`,
	} {
		if _, rpcErr := promptsGet(json.RawMessage(bad)); rpcErr == nil || rpcErr.Code != -32602 {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestCompletionCompleteReturnsSeatsAndIDs(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	recordingCLI(srv, func([]string) ([]byte, error) {
		return []byte(`{"rows":[{"engagement_id":"eng_01aaaaaaaaaaaaaaaaaaaaaaaa"},{"engagement_id":"eng_01bbbbbbbbbbbbbbbbbbbbbbbb"},{"engagement_id":"eng_02cccccccccccccccccccccccc"}]}`), nil
	})
	values := func(params string) []interface{} {
		res, rpcErr := srv.complete(context.Background(), json.RawMessage(params))
		if rpcErr != nil {
			t.Fatal(rpcErr.Message)
		}
		raw, _ := json.Marshal(res)
		var m map[string]map[string]interface{}
		_ = json.Unmarshal(raw, &m)
		return m["completion"]["values"].([]interface{})
	}
	if got := values(`{"ref":{"type":"ref/prompt","name":"ask"},"argument":{"name":"seat","value":"c"}}`); !reflect.DeepEqual(got, []interface{}{"codex", "claude", "copilot"}) {
		t.Errorf("seat completion = %v", got)
	}
	if got := values(`{"ref":{"type":"ref/prompt","name":"panel"},"argument":{"name":"seats","value":"codex,ge"}}`); !reflect.DeepEqual(got, []interface{}{"codex,gemini"}) {
		t.Errorf("seats completion = %v", got)
	}
	if got := values(`{"ref":{"type":"ref/resource","uri":"peer://engagements/{id}/status"},"argument":{"name":"id","value":"eng_01"}}`); !reflect.DeepEqual(got, []interface{}{"eng_01bbbbbbbbbbbbbbbbbbbbbbbb", "eng_01aaaaaaaaaaaaaaaaaaaaaaaa"}) {
		t.Errorf("id completion = %v", got)
	}
	if got := values(`{"ref":{"type":"ref/prompt","name":"ask"},"argument":{"name":"question","value":"x"}}`); len(got) != 0 {
		t.Errorf("free-text argument completed: %v", got)
	}
}
