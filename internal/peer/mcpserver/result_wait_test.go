package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestPeerResultWaitSecondsArgv(t *testing.T) {
	srv := &Server{cfg: Config{Getenv: func(string) string { return "" }}}
	argv, err := srv.cliArgv(peerResultTool.Name, json.RawMessage(`{"id":"eng_x","wait_seconds":30}`))
	if err != nil {
		t.Fatal(err)
	}
	if !hasArg(argv, "--wait") || argv[3] != "30s" || !hasArg(argv, "eng_x") {
		t.Fatalf("argv = %q, want --wait 30s on eng_x", argv)
	}
	for _, bad := range []string{`{"latest":true,"wait_seconds":5}`, `{"id":"eng_x","wait_seconds":0}`, `{"id":"eng_x","wait_seconds":601}`} {
		if _, err := srv.cliArgv(peerResultTool.Name, json.RawMessage(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestPeerResultWaitTimeoutIsAReceiptNotAnError(t *testing.T) {
	receipt := map[string]interface{}{"kind": "timeout", "engagement_id": "eng_x", "timeout": "1s", "still_running": true, "hint": "still running; read it later", "next": []interface{}{"a", "b"}, "next_check_after_seconds": float64(2), "budget": nil}
	raw, _ := json.Marshal(receipt)
	srv := &Server{cfg: Config{Getenv: func(string) string { return "" }, RunCLI: func(_ context.Context, args []string) ([]byte, []byte, error) {
		return raw, nil, resultWaitExitErr(6)
	}}}
	res := srv.callCLITool(context.Background(), peerResultTool.Name, json.RawMessage(`{"id":"eng_x","wait_seconds":1}`))
	if res.IsError || len(res.Content) != 1 || !strings.Contains(res.Content[0].Text, "still running") {
		t.Fatalf("timeout result = %+v", res)
	}
	got, _ := json.Marshal(res.StructuredContent)
	var back map[string]interface{}
	json.Unmarshal(got, &back)
	wait, ok := back["wait"].(map[string]interface{})
	if !ok || wait["ended"] != "deadline" {
		t.Fatalf("timed result omitted its deadline outcome: %v", back)
	}
	delete(back, "wait")
	if !reflect.DeepEqual(back, receipt) {
		t.Fatalf("structuredContent = %v, want the CLI object %v", back, receipt)
	}
}

type resultWaitExit int

func (e resultWaitExit) Error() string { return "exit status" }
func (e resultWaitExit) ExitCode() int { return int(e) }

func resultWaitExitErr(code int) error { return resultWaitExit(code) }
