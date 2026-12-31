package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const judgeID = "eng_0123456789abcdefghjkmnpqrs"

func judgePage(t *testing.T, example int) string {
	t.Helper()
	raw, err := os.ReadFile("../../../schemas/examples-judge.v1.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var page, doc map[string]interface{}
	if err := json.Unmarshal([]byte(presentationResultJSON), &page); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(strings.Split(string(raw), "\n")[example]), &doc); err != nil {
		t.Fatal(err)
	}
	doc["response_text"] = nil
	page["judge"] = doc
	page["next_steps"] = []interface{}{map[string]interface{}{"why": "w", "cli": "c"}}
	out, _ := json.Marshal(page)
	return string(out)
}

func callJudge(t *testing.T, args string, run func([]string) (string, error)) (*toolResult, [][]string) {
	t.Helper()
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var calls [][]string
	srv.cfg.RunCLI = func(_ context.Context, argv []string) ([]byte, []byte, error) {
		calls = append(calls, argv)
		out, err := run(argv)
		return []byte(out), nil, err
	}
	return srv.callPeerJudge(context.Background(), json.RawMessage(args), t.TempDir()), calls
}

func validateJudgeOutput(t *testing.T, structured interface{}) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	data, _ := json.Marshal([]interface{}{peerJudgeTool.OutputSchema, structured})
	script := `const Ajv=require('ajv/dist/2020');const add=require('ajv-formats');const [s,d]=JSON.parse(require('fs').readFileSync(0,'utf8'));const ajv=new Ajv({strict:false});add(ajv);const v=ajv.compile(s);if(!v(d)){console.error(JSON.stringify(v.errors));process.exit(1)}`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "../../.."
	cmd.Stdin = strings.NewReader(string(data))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestPeerJudgeStartsOneJudgeAndReturnsItsVerdict(t *testing.T) {
	result, calls := callJudge(t, `{"id":"eng_one","seat":"claude","model":"opus","wait_seconds":5}`, func(argv []string) (string, error) {
		if argv[0] == "judge" {
			return `{"engagement_id":"` + judgeID + `","hint":"h","budget":null}`, nil
		}
		return judgePage(t, 0), nil
	})
	if len(calls) != 2 || !reflect.DeepEqual(calls[0], []string{"judge", "eng_one", "claude@opus", "--detach", "--json"}) || !reflect.DeepEqual(calls[1][:4], []string{"result", judgeID, "--json", "--wait"}) {
		t.Fatalf("argv %q", calls)
	}
	doc, _ := result.StructuredContent.(map[string]interface{})
	if result.IsError || doc["verdict"] != "revise" || doc["response_text"] != presentationAnswer || doc["next_steps"] == nil {
		t.Fatalf("%+v", result)
	}
	text := result.Content[0].Text
	if !strings.HasPrefix(text, "Verdict: revise (medium confidence).\n\n"+providerAnswerPrefix) {
		t.Fatalf("text %q", text)
	}
	validateJudgeOutput(t, doc)
}

func TestPeerJudgeNeverReadsAsAnAcceptWithoutAVerdict(t *testing.T) {
	result, _ := callJudge(t, `{"id":"eng_one"}`, func(argv []string) (string, error) {
		if argv[0] == "judge" {
			return `{"engagement_id":"` + judgeID + `","hint":"h","budget":null}`, nil
		}
		return strings.Replace(judgePage(t, 2), `"error":"`, `"error":"Verdict: accept `, 1), nil
	})
	if first, _, _ := strings.Cut(result.Content[0].Text, "\n"); strings.Contains(first, "Verdict: accept") {
		t.Errorf("the headline repeats the judge's words: %s", first)
	}
	if !strings.HasPrefix(result.Content[0].Text, "No verdict: ") || !strings.Contains(result.Content[0].Text, "Do not read this as an accept.") {
		t.Fatalf("%q", result.Content[0].Text)
	}
	validateJudgeOutput(t, result.StructuredContent)
}

func TestPeerJudgeDetachAndTimeoutKeepTheId(t *testing.T) {
	started := `{"engagement_id":"` + judgeID + `","hint":"h","budget":null}`
	result, calls := callJudge(t, `{"id":"eng_one","detach":true}`, func([]string) (string, error) { return started, nil })
	if len(calls) != 1 || result.IsError || !strings.Contains(result.Content[0].Text, judgeID) {
		t.Fatalf("%q %+v", calls, result)
	}
	validateJudgeOutput(t, result.StructuredContent)
	result, _ = callJudge(t, `{"id":"eng_one"}`, func(argv []string) (string, error) {
		if argv[0] == "judge" {
			return started, nil
		}
		return `{"kind":"timeout","engagement_id":"` + judgeID + `","still_running":true,"hint":"still running"}`, resultWaitExit(exitAskWaitTimeout)
	})
	if result.IsError || result.Content[0].Text != "still running" {
		t.Fatalf("%+v", result)
	}
	validateJudgeOutput(t, result.StructuredContent)
}

func TestPeerJudgeRefusals(t *testing.T) {
	for _, args := range []string{`{}`, `{"id":"--json"}`, `{"id":"e","seat":"nobody"}`, `{"id":"e","model":"m"}`, `{"id":"e","detach":true,"wait_seconds":3}`, `{"id":"e","criteria":"absent.md"}`} {
		result, calls := callJudge(t, args, func([]string) (string, error) { return "", nil })
		if !result.IsError || len(calls) != 0 {
			t.Errorf("%s reached the CLI: %q %+v", args, calls, result)
		}
	}
	result, calls := callJudge(t, `{"id":"eng_one"}`, func([]string) (string, error) {
		return `{"budget":null,"kind":"cli_error","error":{"code":"judge_of_judge","message":"that is a verdict"},"engagement_id":"eng_one"}`, resultWaitExit(3)
	})
	if !result.IsError || len(calls) != 1 || !strings.Contains(result.Content[0].Text, "that is a verdict") || strings.Contains(result.Content[0].Text, "may have started") {
		t.Fatalf("%q %+v", calls, result)
	}
	for _, out := range []string{"", "{", "{}"} {
		result, _ = callJudge(t, `{"id":"eng_one"}`, func([]string) (string, error) { return out, resultWaitExit(1) })
		if !result.IsError || !strings.Contains(result.Content[0].Text, "check peer_status") {
			t.Errorf("%q: %+v", out, result)
		}
	}
}

func TestPeerJudgeCriteriaIsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "criteria.md")
	if err := os.WriteFile(path, []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]interface{}{"id": "eng_one", "detach": true, "criteria": path})
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var file, text string
	srv.cfg.RunCLI = func(_ context.Context, argv []string) ([]byte, []byte, error) {
		if err := os.WriteFile(path, []byte("changed after the check"), 0o600); err != nil {
			t.Fatal(err)
		}
		file, _ = strings.CutPrefix(argv[len(argv)-1], "--criteria=")
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text = string(raw)
		return []byte(`{"engagement_id":"` + judgeID + `","hint":"h","budget":null}`), nil, nil
	}
	if r := srv.callPeerJudge(context.Background(), args, filepath.Dir(path)); r.IsError {
		t.Fatalf("%+v", r)
	}
	if text != "c" {
		t.Errorf("the judge got %q, not what was checked", text)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("%s is left behind: %v", file, err)
	}
}
