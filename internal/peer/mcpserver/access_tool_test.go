package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func callAccess(t *testing.T, args, stdout string, exit error) (*toolResult, []string) {
	t.Helper()
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var argv []string
	srv.cfg.RunCLI = func(_ context.Context, a []string) ([]byte, []byte, error) {
		argv = a
		return []byte(stdout), nil, exit
	}
	return srv.callAccess(context.Background(), json.RawMessage(args)), argv
}

func TestPeerAccessPassesEachActionToTheCommand(t *testing.T) {
	for args, want := range map[string][]string{
		`{"action":"explain","seat":"codex"}`:                                            {"access", "explain", "--json", "ask", "codex"},
		`{"action":"explain","job":"hire","seat":"codex","role":"builder","model":"-x"}`: {"access", "explain", "--json", "hire", "codex", "--role=builder", "--model=-x"},
		`{"action":"check","draft":"--all"}`:                                             {"access", "check", "--json", "--text=--all"},
		`{"action":"audit","wider_than":"policy","limit":5}`:                             {"access", "audit", "--json", "--wider-than=policy", "--limit=5"},
		`{"action":"audit","id":"eng_01m6jbdbzcgcey67j8qwqdbqnc"}`:                       {"access", "audit", "--json", "eng_01m6jbdbzcgcey67j8qwqdbqnc"},
		`{"action":"settings"}`:                                                          {"access", "settings", "--json"},
	} {
		if _, argv := callAccess(t, args, `{"kind":"access_settings","settings":[]}`, nil); !reflect.DeepEqual(argv, want) {
			t.Errorf("%s\n got %q\nwant %q", args, argv, want)
		}
	}
}

func TestPeerAccessRefusesArgumentsOfAnotherAction(t *testing.T) {
	for _, args := range []string{
		`{}`, `{"action":"apply"}`, `{"action":"explain"}`, `{"action":"explain","seat":"nobody"}`, `{"action":"check"}`,
		`{"action":"check","draft":"x","role":"builder"}`, `{"action":"audit","draft":"x"}`, `{"action":"audit","id":"--all"}`, `{"action":"audit","wider_than":"../x"}`,
	} {
		result, argv := callAccess(t, args, `{"kind":"access_settings"}`, nil)
		if !result.IsError || argv != nil {
			t.Errorf("%s ran %q: %+v", args, argv, result)
		}
	}
}

func TestPeerAccessGivesARefusalAsAnAnswer(t *testing.T) {
	refused := `{"kind":"access_explain","starts":false,"refusal":{"code":"role_over_policy","message":"m","ask_person":"Allow web: on in policy.yaml."}}`
	result, _ := callAccess(t, `{"action":"explain","seat":"codex"}`, refused, errors.New("exit status 3"))
	if result.IsError || result.StructuredContent.(map[string]interface{})["starts"] != false || !strings.Contains(result.Content[0].Text, "Allow web: on in policy.yaml.") {
		t.Fatalf("%+v", result)
	}
	result, _ = callAccess(t, `{"action":"audit","wider_than":"gone"}`, `{"kind":"cli_error","error":{"code":"usage_error","message":"no role gone"}}`, errors.New("exit status 2"))
	if !result.IsError || !strings.Contains(result.Content[0].Text, "no role gone") {
		t.Fatalf("%+v", result)
	}
}
