package mcpserver

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCLIErrorTextReachesMCPInToolTerms(t *testing.T) {
	exit5 := errors.New("exit status 5")
	cases := []struct {
		name           string
		tool, args     string
		stdout, stderr string
		want           []string
		forbid         []string
	}{
		{"guarded result --latest on empty state", "peer_result", `{"latest":true}`,
			`{"budget":null,"kind":"cli_error","error":{"code":"transaction_failed","message":"no engagement has a captured result yet; name one explicitly once something has finished"}}`,
			"peer result: no engagement has a captured result yet; name one explicitly once something has finished\n",
			[]string{"peer_result: no engagement has a captured result yet"}, nil},
		{"stderr only, no object (an older binary)", "peer_result", `{"latest":true}`, "",
			"peer result: no engagement has a captured result yet; name one explicitly once something has finished\n",
			[]string{"peer_result: no engagement has a captured result yet"}, []string{"retry with the CLI", "peer result:"}},
		{"missing engagement names the tool", "peer_status", `{"id":"eng_nope"}`,
			`{"budget":null,"kind":"cli_error","error":{"code":"transaction_failed","message":"no engagement eng_nope (peer status lists them)"},"engagement_id":"eng_nope"}`, "",
			[]string{"no engagement eng_nope (peer_status lists them)"}, []string{"peer status"}},
		{"private cause points at peer_doctor", "peer_result", `{"id":"eng_x"}`,
			`{"budget":null,"kind":"cli_error","error":{"code":"transaction_failed","message":"result unavailable (set PEER_DEBUG=1 for details)"},"engagement_id":"eng_x"}`, "",
			[]string{"result unavailable (run peer_doctor to check this installation)"}, []string{"PEER_DEBUG"}},
		{"usage advice names the tool argument", "peer_result", `{"id":"eng_x"}`,
			`{"budget":null,"kind":"cli_error","error":{"code":"usage_error","message":"name one <engagement-id>; if it is unknown, run \"peer status --all\" for timestamped candidates. --latest is only a guess"}}`, "",
			[]string{"call peer_status with all=true", "latest=true is only a guess"}, []string{"peer status", "--latest"}},
		{"steer refusal names peer_steer", "peer_steer", `{"id":"eng_x","message":"m"}`,
			`{"budget":null,"kind":"cli_error","error":{"code":"transaction_failed","message":"could not resume engagement: peer nudge needs a recorded session"},"engagement_id":"eng_x"}`, "",
			[]string{"peer_steer: could not resume engagement: peer_steer needs"}, nil},
		{"nothing at all", "peer_result", `{"latest":true}`, "", "",
			[]string{"without a diagnostic", "peer_doctor"}, []string{"retry with the CLI"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
			srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
				return []byte(tc.stdout), []byte(tc.stderr), exit5
			}
			responses := runLines(t, srv, out, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tc.tool+`","arguments":`+tc.args+`}}`)
			result := responses[0]["result"].(map[string]interface{})
			if result["isError"] != true {
				t.Fatalf("a failed verb must be a tool error: %+v", result)
			}
			text := result["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("text %q lacks %q", text, w)
				}
			}
			for _, f := range tc.forbid {
				if strings.Contains(text, f) {
					t.Errorf("text %q still says %q", text, f)
				}
			}
		})
	}
}
