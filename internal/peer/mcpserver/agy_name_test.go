package mcpserver

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestAgyNamesGeminiOverMCP(t *testing.T) {
	for args, want := range map[string][]string{
		`{"seat":"agy","request":"q","detach":true}`:                                             {"ask", "gemini"},
		`{"seats":["codex","agy"],"request":"q","detach":true}`:                                  {"ask", "--voice", "codex", "--voice", "gemini"},
		`{"voices":[{"seat":"agy","persona":"A"},{"seat":"codex"}],"request":"q","detach":true}`: {"ask", "--voice", "gemini:A", "--voice", "codex"},
	} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		calls := recordingCLI(srv, func([]string) ([]byte, error) { return []byte(`{}`), nil })
		callTool(t, srv, "peer_ask", args)
		if len(*calls) == 0 || !reflect.DeepEqual((*calls)[0][:len(want)], want) {
			t.Errorf("%s ran %q, want %q first", args, *calls, want)
		}
	}

	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func([]string) ([]byte, error) { return []byte(`{}`), nil })
	if res := callTool(t, srv, "peer_ask", `{"seats":["agy","gemini"],"request":"q"}`); !res.IsError || len(*calls) != 0 {
		t.Errorf("agy and gemini together ran %q: %+v", *calls, res)
	}
	if argv, err := srv.hireArgv(json.RawMessage(`{"seat":"agy","request":"q"}`)); err != nil || argv[len(argv)-3] != "gemini" {
		t.Errorf("peer_hire agy: %q, %v", argv, err)
	}
	for _, params := range []string{
		`{"name":"ask","arguments":{"seat":"agy","question":"q"}}`,
		`{"name":"panel","arguments":{"seats":"codex,agy","question":"q"}}`,
	} {
		res, rpcErr := promptsGet(json.RawMessage(params))
		if rpcErr != nil {
			t.Errorf("%s: %s", params, rpcErr.Message)
			continue
		}
		raw, _ := json.Marshal(res)
		if !strings.Contains(string(raw), "gemini") || strings.Contains(string(raw), "agy") {
			t.Errorf("%s wrote %s", params, raw)
		}
	}
}
