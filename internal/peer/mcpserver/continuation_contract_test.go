package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func TestAdvertisedContinuationCallsUseTheRealResultDecoder(t *testing.T) {
	const id = "eng_0123456789abcdefghjkmnpqr"
	digest := strings.Repeat("a", 64)
	nextOffset := int64(12)
	out := resultjson.Output{EngagementID: id, Response: &resultjson.Response{SHA256: digest, Bytes: 24}}
	out.ApplyPage(&resultread.Page{
		Snapshot:   &resultread.Snapshot{Envelope: &envelope.Envelope{Response: &envelope.Response{SHA256: digest}}, Turn: 1},
		Text:       "first page",
		Offset:     0,
		EndOffset:  nextOffset,
		NextOffset: &nextOffset,
		MaxBytes:   12,
		TotalBytes: 24,
	})

	out.NextSteps = resultjson.AnswerNextSteps("codex", "", id, false, 1)
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var advertised map[string]interface{}
	if err := json.Unmarshal(raw, &advertised); err != nil {
		t.Fatal(err)
	}
	fixtureBytes, err := os.ReadFile(filepath.Join("testdata", "continuation-calls.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture interface{}
	if err := json.Unmarshal(fixtureBytes, &fixture); err != nil {
		t.Fatal(err)
	}
	toolGoldenBytes, err := os.ReadFile(filepath.Join("testdata", "tools-list.json"))
	if err != nil {
		t.Fatal(err)
	}
	var toolGolden interface{}
	if err := json.Unmarshal(toolGoldenBytes, &toolGolden); err != nil {
		t.Fatal(err)
	}

	nextCall, ok := advertised["next_call"].(map[string]interface{})
	if !ok {
		t.Fatalf("paged result omits next_call: %s", raw)
	}
	srv := &Server{cfg: Config{Getenv: func(string) string { return "" }}}
	for _, source := range []struct {
		name  string
		value interface{}
	}{
		{"tool golden", toolGolden},
		{"fixture", fixture},
		{"generated paged result", advertised},
	} {
		walkAdvertisedCalls(t, srv, source.name, source.value)
	}

	arguments := nextCall["arguments"].(map[string]interface{})
	argumentsRaw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	actions, ok := advertised["next_actions"].([]interface{})
	if !ok || len(actions) != 1 {
		t.Fatalf("paged result next_actions = %#v, want one recovery operation", advertised["next_actions"])
	}
	action, _ := actions[0].(map[string]interface{})
	if !reflect.DeepEqual(action, nextCall) {
		t.Fatalf("next_actions must repeat the typed next_call operation:\n next_call=%#v\n next_actions=%#v", nextCall, actions)
	}

	bad := append(append([]byte(nil), argumentsRaw[:len(argumentsRaw)-1]...), []byte(`,"uri":"peer://unsupported"}`)...)
	if _, err := srv.cliArgv(peerResultTool.Name, bad); err == nil {
		t.Fatalf("real decoder accepted unsupported advertised argument: %s", bad)
	}

	retrievalURI, _ := advertised["retrieval_uri"].(string)
	fromTool, err := srv.cliArgv(peerResultTool.Name, json.RawMessage(`{"id":"`+id+`","turn":1,"max_bytes":12}`))
	if err != nil {
		t.Fatal(err)
	}
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if !reflect.DeepEqual(args, fromTool) {
			t.Fatalf("retrieval_uri argv = %q, want %q", args, fromTool)
		}
		return raw, nil, nil
	}
	resourceParams, err := json.Marshal(map[string]string{"uri": retrievalURI})
	if err != nil {
		t.Fatal(err)
	}
	resource, rpcErr := srv.readResource(context.Background(), resourceParams)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	contents := resource.(map[string]interface{})["contents"].([]map[string]interface{})
	var followed map[string]interface{}
	if len(contents) != 1 || json.Unmarshal([]byte(contents[0]["text"].(string)), &followed) != nil {
		t.Fatalf("retrieval_uri contents = %#v", contents)
	}
	if !reflect.DeepEqual(followed["page"], advertised["page"]) || !reflect.DeepEqual(followed["response"], advertised["response"]) || followed["turn"] != advertised["turn"] {
		t.Fatalf("retrieval_uri changed page evidence:\n got=%#v\nwant=%#v", followed, advertised)
	}
}

func walkAdvertisedCalls(t *testing.T, srv *Server, source string, value interface{}) {
	t.Helper()
	switch current := value.(type) {
	case map[string]interface{}:
		tool, hasTool := current["tool"].(string)
		arguments, hasArguments := current["arguments"].(map[string]interface{})
		if hasTool {
			if !hasArguments {
				t.Fatalf("%s has a partial advertised call: %#v", source, current)
			}
			raw, err := json.Marshal(arguments)
			if err != nil {
				t.Fatal(err)
			}
			switch tool {
			case peerAskTool.Name:
				err = decodeStrict(raw, &askToolArgs{})
			case peerJudgeTool.Name:
				var args judgeToolArgs
				if err = decodeStrict(raw, &args); err == nil {
					_, err = args.argv()
				}
			default:
				_, err = srv.cliArgv(tool, raw)
			}
			if err != nil {
				t.Fatalf("%s advertised call %s rejects unchanged arguments %s: %v", source, tool, raw, err)
			}
		}
		for _, child := range current {
			walkAdvertisedCalls(t, srv, source, child)
		}
	case []interface{}:
		for _, child := range current {
			walkAdvertisedCalls(t, srv, source, child)
		}
	}
}
