package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/mcpserver"
)

func TestMCPAskWaitSecondsAgainstTheRealCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake-seat script")
	}
	root := t.TempDir()
	t.Cleanup(func() {
		agyfreeze.SweepStale(root, "peer-seat-frozen-", func(int) bool { return false })
	})
	binary := filepath.Join(root, "peer")
	if out, err := exec.Command("go", "build", "-tags", "standins", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build actual CLI: %v %s", err, out)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(root, "release")
	buildNativeSeat(t, filepath.Join(bin, "codex"), nativeSeatConfig{
		WaitForFile:  release,
		ArtifactText: "wait fixture answer",
		ResponseText: "wait fixture answer",
	})
	state := filepath.Join(root, "state")
	useVendorSandbox(t, filepath.Join(root, "config"))
	env := []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin", "PEERROBOTS_DIR=" + state, "XDG_CONFIG_HOME=" + filepath.Join(root, "config"), "TMPDIR=" + root}
	run := func(args ...string) ([]byte, int) {
		cmd := exec.Command(binary, args...)
		cmd.Dir = root
		cmd.Env = env
		out, err := cmd.Output()
		code := 0
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return out, code
	}
	call := func(name, args string) map[string]interface{} {
		t.Helper()
		cmd := exec.Command(binary, "mcp-serve")
		cmd.Dir = root
		cmd.Env = env
		cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}` + "\n")
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("MCP subprocess: %v %s", err, &diag)
		}
		var resp struct {
			Result map[string]interface{} `json:"result"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &resp); err != nil || resp.Result == nil {
			t.Fatalf("decode MCP response %q: %v", out, err)
		}
		return resp.Result
	}
	structured := func(result map[string]interface{}) map[string]interface{} {
		t.Helper()
		if result["isError"] == true {
			t.Fatalf("tool error: %v", result)
		}
		m, ok := result["structuredContent"].(map[string]interface{})
		if !ok {
			t.Fatalf("no structuredContent: %v", result)
		}
		return m
	}

	start := time.Now()
	receipt := structured(call("peer_ask", `{"seat":"codex","request":"slow fixture","wait_seconds":5}`))
	elapsed := time.Since(start)
	t.Logf("wait_seconds=5 returned its receipt after %v", elapsed.Round(time.Millisecond))
	if elapsed > 10*time.Second {
		t.Fatalf("wait_seconds=5 took %v, want well under the seat's 90 s (10 s bound)", elapsed)
	}
	if elapsed < 5*time.Second {
		t.Fatalf("wait_seconds=5 returned after %v, before its own deadline", elapsed)
	}
	id, _ := receipt["engagement_id"].(string)
	if receipt["kind"] != "timeout" || receipt["still_running"] != true || !strings.HasPrefix(id, "eng_") || receipt["hint"] == "" {
		t.Fatalf("receipt = %v", receipt)
	}
	if _, ok := receipt["next_check_after_seconds"].(float64); !ok {
		t.Fatalf("receipt lacks next_check_after_seconds: %v", receipt)
	}

	cliOut, code := run("ask", "codex", "--timeout", "1s", "--json", "--", "slow fixture")
	if code != 6 {
		t.Fatalf("CLI ask --timeout exit=%d, want 6: %s", code, cliOut)
	}
	var cli map[string]interface{}
	if err := json.Unmarshal(cliOut, &cli); err != nil {
		t.Fatal(err)
	}
	if got, want := shapeOf(receipt), shapeOf(cli); !reflect.DeepEqual(got, want) {
		t.Fatalf("MCP receipt and CLI object differ in shape:\nMCP %v\nCLI %v", got, want)
	}

	resultReceipt := structured(call("peer_result", fmt.Sprintf(`{"id":%q,"wait_seconds":1}`, id)))
	if resultReceipt["kind"] != "timeout" || resultReceipt["engagement_id"] != id || resultReceipt["still_running"] != true {
		t.Fatalf("peer_result wait receipt = %v", resultReceipt)
	}
	cliWaitOut, code := run("result", id, "--json", "--wait", "1s")
	if code != 6 {
		t.Fatalf("CLI result --wait exit=%d, want 6: %s", code, cliWaitOut)
	}
	var cliWait map[string]interface{}
	if err := json.Unmarshal(cliWaitOut, &cliWait); err != nil {
		t.Fatal(err)
	}
	if got, want := shapeOf(resultReceipt), shapeOf(cliWait); !reflect.DeepEqual(got, want) {
		t.Fatalf("peer_result wait receipt and CLI result --wait differ in shape:\nMCP %v\nCLI %v", got, want)
	}

	if err := os.WriteFile(release, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitedAnswer := structured(call("peer_result", fmt.Sprintf(`{"id":%q,"wait_seconds":60}`, id)))
	if waitedAnswer["response_text"] != "wait fixture answer" {
		t.Fatalf("peer_result wait answer = %v", waitedAnswer)
	}
	pageBytes := strconv.Itoa(mcpserver.ResultPageBytes(func(string) string { return "" }))
	cliAnswerOut, code := run("result", id, "--json", "--wait", "5s", "--max-bytes", pageBytes)
	if code != 0 {
		t.Fatalf("CLI result --wait exit=%d: %s", code, cliAnswerOut)
	}
	var cliAnswer map[string]interface{}
	if err := json.Unmarshal(cliAnswerOut, &cliAnswer); err != nil {
		t.Fatal(err)
	}
	mcpAnswerWait := requireMap(t, waitedAnswer, "wait")
	cliAnswerWait := requireMap(t, cliAnswer, "wait")
	if mcpAnswerWait["ended"] != "terminal" || cliAnswerWait["ended"] != "terminal" {
		t.Fatalf("peer_result wait answer did not end terminal: MCP %v CLI %v", mcpAnswerWait, cliAnswerWait)
	}
	delete(waitedAnswer, "wait")
	delete(cliAnswer, "wait")
	if !reflect.DeepEqual(waitedAnswer, cliAnswer) {
		t.Fatalf("peer_result wait answer differs from peer result --wait --json:\nMCP %v\nCLI %v", waitedAnswer, cliAnswer)
	}

	polled := structured(call("peer_status", fmt.Sprintf(`{"id":%q,"wait_seconds":60}`, id)))
	rows, _ := polled["rows"].([]interface{})
	if len(rows) != 1 || rows[0].(map[string]interface{})["state"] != "idle" {
		t.Fatalf("long-poll did not end at the finished state: %v", polled)
	}
	waitOut, code := run("wait", id, "--json", "--timeout", "5s")
	if code != 0 {
		t.Fatalf("CLI wait exit=%d: %s", code, waitOut)
	}
	var waited map[string]interface{}
	if err := json.Unmarshal(waitOut, &waited); err != nil {
		t.Fatal(err)
	}
	waitedRows, _ := waited["rows"].([]interface{})
	if len(waitedRows) != 1 {
		t.Fatalf("CLI wait rows = %v", waited["rows"])
	}
	m, c := rows[0].(map[string]interface{}), waitedRows[0].(map[string]interface{})
	for _, k := range []string{"engagement_id", "state", "lease_state", "turns", "verb"} {
		if m[k] != c[k] {
			t.Fatalf("MCP long-poll and CLI wait disagree on %s: %v vs %v", k, m[k], c[k])
		}
	}

	answered := call("peer_ask", `{"seat":"codex","request":"fast fixture","wait_seconds":30}`)
	page := structured(answered)
	answerID, _ := page["engagement_id"].(string)
	if page["response_text"] != "wait fixture answer" || page["budget"] == nil {
		t.Fatalf("fast ask = %v", page)
	}
	maxBytes := strconv.Itoa(mcpserver.ResultPageBytes(func(string) string { return "" }))
	resultOut, code := run("result", answerID, "--json", "--max-bytes", maxBytes)
	if code != 0 {
		t.Fatalf("CLI result exit=%d: %s", code, resultOut)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(resultOut, &result); err != nil {
		t.Fatal(err)
	}
	answerBudget := requireMap(t, page, "budget")
	storedBudget := requireMap(t, result, "budget")
	delete(page, "budget")
	delete(result, "budget")
	if !reflect.DeepEqual(page, result) {
		t.Fatalf("MCP answer differs from peer result --json:\nMCP %v\nCLI %v", page, result)
	}
	assertEquivalentAskBudgetValues(t, answerBudget, storedBudget)
}

func requireMap(t *testing.T, object map[string]interface{}, key string) map[string]interface{} {
	t.Helper()
	value, ok := object[key].(map[string]interface{})
	if !ok {
		t.Fatalf("%s is not an object: %#v", key, object[key])
	}
	return value
}

func assertEquivalentAskBudgetValues(t *testing.T, answer, stored map[string]interface{}) {
	t.Helper()
	decision := requireMap(t, answer, "decision")
	ticket := requireMap(t, stored, "ticket")
	for _, field := range []string{"engagement_id", "limit", "mode", "count_before", "count_after"} {
		if decision[field] != ticket[field] {
			t.Fatalf("budget %s differs: admission=%#v stored=%#v", field, decision[field], ticket[field])
		}
	}
	if decision["charged_units"] != ticket["units"] || decision["charged_units"] != stored["charged_units"] {
		t.Fatalf("budget units differ: admission charged=%#v ticket units=%#v stored charged=%#v", decision["charged_units"], ticket["units"], stored["charged_units"])
	}
	if decision["pool_scope"] != stored["pool_scope"] {
		t.Fatalf("budget pool_scope differs: admission=%#v stored=%#v", decision["pool_scope"], stored["pool_scope"])
	}
}

func shapeOf(v interface{}) []string {
	var out []string
	var walk func(prefix string, v interface{})
	walk = func(prefix string, v interface{}) {
		switch x := v.(type) {
		case map[string]interface{}:
			for k, child := range x {
				walk(prefix+"."+k, child)
			}
		case []interface{}:
			out = append(out, fmt.Sprintf("%s[]", prefix))
			if len(x) > 0 {
				walk(prefix+"[0]", x[0])
			}
		default:
			out = append(out, fmt.Sprintf("%s:%T", prefix, v))
		}
	}
	walk("", v)
	sort.Strings(out)
	return out
}
