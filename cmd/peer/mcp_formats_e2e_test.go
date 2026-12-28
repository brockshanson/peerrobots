package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/mcpinspector"
)

type mcpReply struct {
	Tool  string          `json:"tool"`
	Reply json.RawMessage `json:"reply"`
}

func checkMCPFormats(t *testing.T, binary string) func(tool string, result map[string]interface{}) {
	t.Helper()
	var mu sync.Mutex
	var replies []mcpReply
	t.Cleanup(func() {
		node, err := exec.LookPath("node")
		if err != nil || len(replies) == 0 {
			t.Log("node is not installed, or no tool returned an object")
			return
		}
		schemas := map[string]json.RawMessage{}
		for _, r := range replies {
			if schemas[r.Tool] != nil {
				continue
			}
			cmd := exec.Command(binary, "mcp-serve")
			cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"peer://tools/%s/output-schema"}}`+"\n", r.Tool))
			out, err := cmd.Output()
			var resp struct {
				Result struct {
					Contents []struct {
						Text string `json:"text"`
					} `json:"contents"`
				} `json:"result"`
			}
			if err != nil || json.Unmarshal(out, &resp) != nil || len(resp.Result.Contents) != 1 {
				t.Fatalf("published format of %s: %v %s", r.Tool, err, out)
			}
			schemas[r.Tool] = json.RawMessage(resp.Result.Contents[0].Text)
		}
		input, err := json.Marshal(map[string]interface{}{"schemas": schemas, "replies": replies})
		if err != nil {
			t.Fatal(err)
		}
		const script = `const Ajv=require('ajv/dist/2020'),add=require('ajv-formats');const {schemas,replies}=JSON.parse(require('fs').readFileSync(0,'utf8'));const checks={},bad=new Set();for(const [tool,schema] of Object.entries(schemas)){const ajv=new Ajv({strict:false,allErrors:true});add(ajv);checks[tool]=ajv.compile(schema)}for(const {tool,reply} of replies)if(!checks[tool](reply))for(const e of checks[tool].errors)bad.add(tool+" "+JSON.stringify(reply).slice(0,240)+' '+e.instancePath+' '+e.message+' '+JSON.stringify(e.params));if(bad.size)throw Error([...bad].join('\n'))`
		cmd := exec.Command(node, "-e", script)
		cmd.Dir, cmd.Stdin = "../..", bytes.NewReader(input)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("a real reply breaks its tool's published format: %v\n%s", err, out)
		}
	})
	return func(tool string, result map[string]interface{}) {
		if reply := result["structuredContent"]; reply != nil {
			raw, _ := json.Marshal(reply)
			mu.Lock()
			defer mu.Unlock()
			replies = append(replies, mcpReply{tool, raw})
		}
	}
}

func TestPublishedFormatsNameEveryErrorCode(t *testing.T) {
	const ids = `writeAskCLIError\(stdout, "(ambiguous_[a-z_]+)"`
	type source struct{ files, code string }
	for schema, want := range map[string]struct {
		least   int
		sources []source
	}{
		"peer-ask-output": {80, []source{
			{"*.go", `(?:fail\(\w+|writeAskCLIError\(stdout), "([a-z_]+)"`},
			{"role_cmd.go", `Code = "([a-z_]+)"`},
			{"json_error_guard.go", `errCode :?= "([a-z_]+)"`},
			{"../../internal/peer/askbudget/*.go", `"(budget_[a-z_]+)"`},
			{"../../internal/peer/denygate/*.go", `Code\w+\s+= "([a-z_]+)"`},
			{"../../internal/peer/role/*.go", `Code\w+\s+= "([a-z_]+)"`},
			{"../../internal/peer/engage/nudge.go", `NudgeNotStartedError\{[^}]*Code: "([a-z_]+)"`},
			{"../../internal/peer/engage/ask.go", `(?:fenceConfigErrorCode = |\tcase driver\.SignIn\w+:\n\t\treturn )"([a-z_]+)"`},
			{"../../internal/peer/driver/kept.go", `CodeLimitCheckFailed\s+= "([a-z_]+)"`},
		}},
		"peer-hire-harvest": {3, []source{{"hire_harvest_cmd.go", `reportHireHarvestError\([^"\n]*"([a-z_]+)"`}, {"delegation_resolve.go", ids}}},
		"peer-hire-land":    {18, []source{{"hire_land_cmd.go", `reportHireLandError\([^"\n]*"([a-z_]+)"`}, {"../../internal/peer/engage/hire_land.go", `\tLand\w+\s+= "([a-z_]+)"`}, {"delegation_resolve.go", ids}}},
		"peer-hire-abandon": {8, []source{{"hire_kill_cmd.go", `reportHireKillError\([^"\n]*"([a-z_]+)"`}, {"delegation_resolve.go", ids}}},
		"peer-reap":         {4, []source{{"reap_cmd.go", `reapFail\([^"\n]*"([a-z_]+)"`}}},
	} {
		format, err := os.ReadFile("../../schemas/" + schema + ".v1.json")
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		named := func(file, code string) {
			found++
			if !bytes.Contains(format, []byte(`"`+code+`"`)) {
				t.Errorf("%s sends %s, which %s does not name", file, code, schema)
			}
		}
		for _, from := range want.sources {
			files, _ := filepath.Glob(from.files)
			before := found
			for _, file := range files {
				if strings.HasSuffix(file, "_test.go") {
					continue
				}
				text, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				for _, match := range regexp.MustCompile(from.code).FindAllSubmatch(text, -1) {
					named(file, string(match[1]))
				}
			}
			if found == before {
				t.Errorf("%s no longer matches %s", from.code, from.files)
			}
		}
		if schema == "peer-ask-output" {
			drivers, _ := filepath.Glob("../../internal/peer/driver/*/*.go")
			for _, file := range drivers {
				if strings.HasSuffix(file, "_test.go") {
					continue
				}
				text, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				parts := strings.Split(string(text), "ProviderNotStarted = true")
				for _, part := range parts[:len(parts)-1] {
					codes := regexp.MustCompile(`"([a-z]+(?:_[a-z]+)+)"`).FindAllStringSubmatch(part, -1)
					named(file, codes[len(codes)-1][1])
				}
			}
		}
		if found < want.least {
			t.Errorf("%s: found only %d codes; the patterns no longer match the source", schema, found)
		}
	}
}

func TestSavedPanelsOpenByIDAndEveryReplyKeepsItsFormat(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake-seat script")
	}
	root := t.TempDir()
	binary := filepath.Join(root, "peer")
	if out, err := exec.Command("go", "build", "-tags", "standins", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build actual CLI: %v %s", err, out)
	}
	bin, release := filepath.Join(root, "bin"), filepath.Join(root, "release")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a long panel answer. ", 1500)
	buildNativeSeat(t, filepath.Join(bin, "codex"), nativeSeatConfig{WaitForFile: release, ArtifactText: long, ResponseText: long})
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	useVendorSandbox(t, filepath.Join(root, "config"))
	env := []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin", "PEERROBOTS_DIR=" + filepath.Join(root, "state"), "XDG_CONFIG_HOME=" + filepath.Join(root, "config"), "TMPDIR=" + root, "MAX_MCP_OUTPUT_TOKENS=5000", "PEER_MCP_EXPERIMENTAL=1"}
	check := checkMCPFormats(t, binary)
	call := func(wantError bool, tool, format string, args ...interface{}) (map[string]interface{}, string) {
		t.Helper()
		arguments := fmt.Sprintf(format, args...)
		cmd := exec.Command(binary, "mcp-serve")
		cmd.Dir, cmd.Env = root, env
		cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{"extensions":{%q:{"mimeTypes":[%q]}}}}}}`+"\n", tool, arguments, mcpinspector.Extension, mcpinspector.MIMEType))
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		var resp struct {
			Result map[string]interface{} `json:"result"`
		}
		if err != nil || json.Unmarshal(out, &resp) != nil || resp.Result == nil {
			t.Fatalf("%s %s: %v %s %s", tool, arguments, err, out, &diag)
		}
		text, _ := resp.Result["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if failed := resp.Result["isError"] == true; failed != wantError {
			t.Fatalf("%s %s: error %v, want %v: %s", tool, arguments, failed, wantError, text)
		}
		check(tool, resp.Result)
		structured, _ := resp.Result["structuredContent"].(map[string]interface{})
		return structured, text
	}

	cli := func(want int, args ...string) string {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Dir, cmd.Env = root, env
		out, err := cmd.Output()
		if got := cmd.ProcessState.ExitCode(); got != want {
			t.Errorf("peer %v: %v %.2000s", args, err, out)
		}
		return string(out)
	}
	const voices = `"voices":[{"seat":"codex","persona":"Architect"},{"seat":"codex","persona":"Reviewer"}],"request":"panel fixture"`
	started, _ := call(false, "peer_ask", `{%s,"detach":true}`, voices)
	parent, _ := started["parent_engagement_id"].(string)
	if _, text := call(false, "peer_result", `{"id":%q}`, parent); !strings.Contains(text, "0 answered, 2 running") {
		t.Errorf("a panel with no answer yet: %s", text)
	}
	waiting, _ := call(false, "peer_result", `{"id":%q,"wait_seconds":1}`, parent)
	if waiting["kind"] != "timeout" || waiting["engagement_id"] != parent {
		t.Errorf("a panel still running after the wait: %v", waiting)
	}
	call(false, "peer_status", `{"id":%q}`, parent)
	late, _ := call(false, "peer_ask", `{%s,"wait_seconds":1}`, voices)
	cut, _ := call(false, "peer_ask", `{%s,"wait_seconds":1}`, voices)
	stopped := cut["voices"].([]interface{})[0].(map[string]interface{})["engagement_id"].(string)
	cli(0, "ask", "kill", stopped)
	call(false, "peer_ask", `{"seat":"codex","request":"slow","wait_seconds":1}`)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []interface{}{parent, late["parent_engagement_id"]} {
		panel, text := call(false, "peer_result", `{"id":%q,"wait_seconds":60}`, id)
		answers := panel["voices"].([]interface{})
		if panel["state"] != "complete" || len(answers) != 2 {
			t.Fatalf("saved panel = %v", panel)
		}
		for _, v := range answers {
			if result, _ := v.(map[string]interface{})["result"].(map[string]interface{}); result["response_text"] != long {
				t.Errorf("a voice's long answer is not whole: %.200v", result)
			}
		}
		if !strings.Contains(text, "[1] codex · Reviewer · success") || !strings.Contains(text, "Read this voice whole with peer_result id ") {
			t.Errorf("saved panel text = %.400s", text)
		}
		again, _ := call(false, "peer_result", `{"id":%q}`, id)
		paged, _ := call(false, "peer_result", `{"id":%q,"max_bytes":64}`, id)
		if !reflect.DeepEqual(panel, again) || !reflect.DeepEqual(panel, paged) {
			t.Error("the same saved panel read differently")
		}
		for _, only := range []string{`"metadata_only":true`, `"findings":true`, `"turn":1`} {
			if _, text := call(true, "peer_result", `{"id":%q,%s}`, id, only); !strings.Contains(text, "peer_result "+id.(string)) || strings.Contains(text, "flag") {
				t.Errorf("%s on a panel: %s", only, text)
			}
		}
	}
	half, text := call(false, "peer_result", `{"id":%q,"wait_seconds":60}`, cut["parent_engagement_id"])
	if status := half["voices"].([]interface{})[0].(map[string]interface{})["result"].(map[string]interface{})["status"]; status != "cancelled" || !strings.Contains(text, "1 answered") {
		t.Errorf("a panel with one cancelled voice (%v): %s", status, text)
	}
	call(true, "peer_result", `{"id":%q}`, stopped)
	cli(0, "ledger", "seats")
	brief := filepath.Join(root, "brief")
	if err := os.Mkdir(brief, 0o700); err != nil {
		t.Fatal(err)
	}
	buildNativeSeat(t, filepath.Join(brief, "codex"), nativeSeatConfig{ArtifactText: "short", ResponseText: "short"})
	env[1] = "PATH=" + brief + ":" + strings.TrimPrefix(env[1], "PATH=")
	var judged map[string]interface{}
	if err := json.Unmarshal([]byte(cli(0, "ask", "--voice", "codex:a", "--voice", "codex:b", "--synthesize", "codex", "judge", "--json")), &judged); err != nil {
		t.Fatal(err)
	}
	synthesis, _ := call(false, "peer_result", `{"id":%q}`, judged["synthesis"].(map[string]interface{})["engagement_id"])
	if synthesis["synthesis"] == nil {
		t.Errorf("the synthesis result lost its sources: %v", synthesis)
	}
	for _, git := range [][]string{{"init", "-q"}, {"add", "blob.bin", "notes.txt"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "first"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qam", "second"}} {
		for name, body := range map[string]string{"blob.bin": "\x00" + git[len(git)-1], "notes.txt": git[len(git)-1]} {
			if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("git", git...)
		cmd.Dir, cmd.Env = root, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", git, err, out)
		}
	}
	call(false, "peer_ask", `{"request":"review","review":"HEAD~1","seat":"codex","wait_seconds":60}`)
	for _, how := range [][]string{{"codex"}, {"codex", "--detach"}, {"codex", "--timeout", "60s"}, {"--voice", "codex:a", "--voice", "codex:b"}} {
		var review map[string]interface{}
		if err := json.Unmarshal([]byte(cli(0, append(append([]string{"ask"}, how...), "--review", "HEAD~1", "review", "--json")...)), &review); err != nil || review["review_skipped"] == nil {
			t.Errorf("%v: the skipped file is missing: %v %v", how, err, review)
		}
		check("peer_ask", map[string]interface{}{"structuredContent": review})
	}
	for _, tool := range []string{"peer_result", "peer_status", "peer_inspect"} {
		call(true, tool, `{"id":"zzzzzz"}`)
	}
	call(true, "peer_steer", `{"id":"zzzzzz","message":"x"}`)
	call(true, "peer_hire_review", `{"plan_id":"zzzzzz"}`)
	panel, _ := call(false, "peer_result", `{"id":%q}`, parent)
	for _, usage := range []string{
		`{"availability":"reported","input":5,"output":null,"thinking":null,"cache_read":null,"cache_write":null,"provider_billed":null,"billing":{"mode":"unknown","evidence":"none","observed":""},"charged_micros":null,"list_equivalent_micros":null,"list_basis":null}`,
		`{"availability":"reported","input":null,"output":null,"thinking":null,"cache_read":null,"cache_write":null,"provider_billed":null,"billing":{"mode":"unknown","evidence":"none","observed":""},"charged_micros":null,"list_equivalent_micros":null,"list_basis":null}`,
		`{"availability":"unreported","input":7,"output":null,"thinking":null,"cache_read":null,"cache_write":null,"provider_billed":null,"billing":{"mode":"unknown","evidence":"none","observed":""},"charged_micros":null,"list_equivalent_micros":null,"list_basis":null}`,
		`{"availability":"unreported","input":null,"output":null,"thinking":null,"cache_read":null,"cache_write":null,"provider_billed":null,"billing":{"mode":"subscription","evidence":"auth_status","observed":"x"},"charged_micros":0,"list_equivalent_micros":null,"list_basis":null}`,
	} {
		half["voices"].([]interface{})[1].(map[string]interface{})["result"].(map[string]interface{})["usage"] = json.RawMessage(usage)
		check("peer_result", map[string]interface{}{"structuredContent": half})
	}
	voice := panel["voices"].([]interface{})[0].(map[string]interface{})["engagement_id"]
	first, _ := call(false, "peer_result", `{"id":%q}`, voice)
	next, _ := json.Marshal(map[string]interface{}{"id": voice, "turn": 1, "offset": first["next"].(map[string]interface{})["offset"], "expected_sha256": first["next"].(map[string]interface{})["expected_sha256"]})
	call(false, "peer_result", `%s`, next)
	call(false, "peer_result", `{"latest":true}`)
	call(false, "peer_result", `{"id":%q,"metadata_only":true}`, voice)
	call(false, "peer_result", `{"id":%q,"findings":true}`, voice)
	call(false, "peer_status", `{"id":%q,"wait_seconds":1}`, voice)
	call(false, "peer_status", `{"all":true}`)
	call(false, "peer_status", `{}`)
	call(false, "peer_steer", `{"id":%q,"message":"go on"}`, voice)
	call(false, "peer_inspect", `{"id":%q}`, parent)
	call(false, "peer_inspect", `{"id":%q}`, voice)
	call(false, "peer_doctor", `{}`)
	call(false, "peer_inspector_read", `{"operation":"status","id":%q}`, voice)
	call(false, "peer_inspector_read", `{"operation":"result","id":%q,"turn":1}`, voice)
	mixed, _ := call(false, "peer_ask", `{"voices":[{"seat":"codex"},{"seat":"claude"}],"request":"one voice fails","wait_seconds":60}`)
	call(false, "peer_result", `{"id":%q}`, mixed["parent_engagement_id"])
	call(false, "peer_status", `{"id":%q}`, mixed["parent_engagement_id"])
	call(true, "peer_ask", `{"seat":"claude","request":"fails","wait_seconds":60}`)
	failed, _ := call(true, "peer_ask", `{"voices":[{"seat":"claude"},{"seat":"claude","persona":"x"}],"request":"all fail","wait_seconds":60}`)
	saved, text := call(true, "peer_result", `{"id":%q}`, failed["parent_engagement_id"])
	if err := os.WriteFile(filepath.Join(root, ".peerrobots.deny"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var denied map[string]interface{}
	if err := json.Unmarshal([]byte(cli(3, "ask", "codex", "denied", "--json")), &denied); err != nil {
		t.Fatal(err)
	}
	check("peer_ask", map[string]interface{}{"structuredContent": denied})
	reason := saved["voices"].([]interface{})[0].(map[string]interface{})["result"].(map[string]interface{})["error"].(map[string]interface{})["message"].(string)
	if !strings.Contains(text, "0 answered, 0 running, 2 failed") || reason == "" || !strings.Contains(text, reason) {
		t.Errorf("a panel that failed hides why (%s): %s", reason, text)
	}
}
