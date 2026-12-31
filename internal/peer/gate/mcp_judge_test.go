package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mcpReply(body string) []byte {
	b, _ := json.Marshal(map[string]interface{}{"result": body, "type": "result", "subtype": "success", "duration_ms": 17, "usage": map[string]int{"input_tokens": 3}, "is_error": false})
	return b
}
func TestMCPJudgeStrictReply(t *testing.T) {
	for _, body := range []string{`{"winner_index":1,"reasoning":"best"}`, "```json\n{\"winner_index\":1,\"reasoning\":\"best\"}\n```", "```\n{\"winner_index\":1,\"reasoning\":\"best\"}\n```"} {
		w, r, e := parseMCPJudgeReply(mcpReply(body), 2)
		if e != nil || w != 1 || r != "best" {
			t.Fatal(w, r, e)
		}
	}
	for name, body := range map[string]string{
		"missing": `{"reasoning":"missing"}`, "missing_with_extra": `{"reasoning":"missing","other":1}`, "null": `{"winner_index":null,"reasoning":"null"}`, "fraction": `{"winner_index":0.5,"reasoning":"fraction"}`, "float": `{"winner_index":1.0,"reasoning":"float"}`, "exponent": `{"winner_index":1e0,"reasoning":"exp"}`, "negative": `{"winner_index":-1,"reasoning":"negative"}`, "outside": `{"winner_index":2,"reasoning":"outside"}`, "string": `{"winner_index":"0","reasoning":"string"}`, "duplicate": `{"winner_index":0,"winner_index":1,"reasoning":"ambiguous"}`, "case": `{"WINNER_INDEX":0,"reasoning":"case"}`, "extra": `{"winner_index":0,"reasoning":"extra","other":1}`, "reason_missing": `{"winner_index":0}`, "reason_null": `{"winner_index":0,"reasoning":null}`, "reason_blank": `{"winner_index":0,"reasoning":" "}`, "trailing": `{"winner_index":0,"reasoning":"one"} {}`, "array": `[0]`, "prose": "best is zero", "badfence": "```python\n{\"winner_index\":0,\"reasoning\":\"wrong\"}\n```"} {
		t.Run(name, func(t *testing.T) {
			w, r, e := parseMCPJudgeReply(mcpReply(body), 2)
			var typed *MCPJudgeError
			if !errors.As(e, &typed) || typed.Code != "invalid_reply" || w != 0 || r != "" {
				t.Fatal("malformed decision became winner", w, r, e)
			}
		})
	}
	for _, reply := range [][]byte{[]byte(`{"result":null}`), []byte{0xff}, []byte(`{"metadata":true}`), []byte(`{"result":"{}","result":"{}"}`), append(mcpReply(`{"winner_index":0,"reasoning":"one"}`), []byte(`{}`)...), []byte(`{"result":"{\"winner_index\":0,\"reasoning\":\"bad\"}","is_error":true}`)} {
		if _, _, e := parseMCPJudgeReply(reply, 2); e == nil {
			t.Fatal("invalid outer accepted", string(reply))
		}
	}
	if w, _, e := parseJudgeReply(mcpReply(`{"reasoning":"no number"}`)); e == nil {
		t.Fatal("a reply without a winner picked one", w)
	}
}
func TestMCPJudgePromptExactBoundary(t *testing.T) {
	cs := candidates("success", "success")
	cs[0].Response = ""
	cs[1].Response = ""
	p, e := mcpJudgePrompt(cs)
	if e != nil {
		t.Fatal(e)
	}
	cs[0].Response = strings.Repeat("x", MCPJudgeMaxPromptBytes-len(p))
	p, e = mcpJudgePrompt(cs)
	if e != nil || len(p) != MCPJudgeMaxPromptBytes {
		t.Fatal(len(p), e)
	}
	cs[0].Response += "x"
	called := false
	j := MCPClaudeJudge{commandContext: func(context.Context, string, ...string) *exec.Cmd {
		called = true
		t.Fatal("oversize reached process factory")
		return nil
	}}
	if _, _, e = j.Judge(context.Background(), cs); e == nil || called {
		t.Fatal("oversize prompt accepted")
	}
	cs[0].Response = ""
	cs[0].Status = strings.Repeat("s", MCPJudgeMaxPromptBytes)
	if _, e = mcpJudgePrompt(cs); e == nil {
		t.Fatal("framing not counted")
	}
}
func fakeMCPJudge(t *testing.T, mode string) (MCPClaudeJudge, string, *int) {
	t.Helper()
	receipt := filepath.Join(t.TempDir(), "process.json")
	calls := new(int)
	return MCPClaudeJudge{commandContext: func(ctx context.Context, name string, args ...string) *exec.Cmd {
		*calls++
		if name != "claude" || strings.Join(args, " ") != "--print --model sonnet --output-format json --tools= --disallowedTools=mcp__* --strict-mcp-config --mcp-config {\"mcpServers\":{}} --restricted --no-session-persistence" {
			t.Fatal(name, args)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > MCPJudgeTimeout || time.Until(deadline) <= 0 {
			t.Fatal("timeout not bounded", deadline)
		}
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMCPJudgeProcessHelper$", "--", mode)
		cmd.Env = []string{"PEER_JUDGE_HELPER=1", "PEER_JUDGE_RECEIPT=" + receipt}
		return cmd
	}}, receipt, calls
}
func TestMCPJudgeActualProcessPositiveAndBounds(t *testing.T) {
	j, receipt, calls := fakeMCPJudge(t, "positive")
	d, e := Pick(context.Background(), candidates("success", "success"), j)
	if e != nil || d.WinnerIndex != 1 || d.Source != "claude-judge" || *calls != 1 {
		t.Fatal(d, e, *calls)
	}
	b, e := os.ReadFile(receipt)
	if e != nil || !strings.Contains(string(b), "candidate 1") {
		t.Fatal("actual helper did not consume whole stdin", string(b), e)
	}
	for _, mode := range []string{"stdout_overflow", "stderr_overflow", "combined_overflow", "malformed", "exit"} {
		t.Run(mode, func(t *testing.T) {
			j, receipt, calls := fakeMCPJudge(t, mode)
			w, r, e := j.Judge(context.Background(), candidates("success", "success"))
			var typed *MCPJudgeError
			if !errors.As(e, &typed) || w != 0 || r != "" || *calls != 1 {
				t.Fatal(w, r, e, *calls)
			}
			expected := "output_too_large"
			if mode == "malformed" {
				expected = "invalid_reply"
			}
			if mode == "exit" {
				expected = "process_failed"
			}
			if typed.Code != expected || strings.Contains(e.Error(), "SECRET") {
				t.Fatal("wrong or leaked process error", e)
			}
			if _, e = os.Stat(receipt); e != nil {
				t.Fatal("no actual helper positive", e)
			}
			if strings.Contains(fmt.Sprint(e), "SECRET") {
				t.Fatal("stderr leaked")
			}
		})
	}
}
func TestMCPJudgeEarlierDeadlineAndWaitDelay(t *testing.T) {
	for _, mode := range []string{"sleep", "pipe_child"} {
		t.Run(mode, func(t *testing.T) {
			for limit := 250 * time.Millisecond; ; limit *= 4 {
				j, receipt, calls := fakeMCPJudge(t, mode)
				ctx, cancel := context.WithTimeout(context.Background(), limit)
				start := time.Now()
				_, _, e := j.Judge(ctx, candidates("success", "success"))
				cancel()
				if e == nil || time.Since(start) > limit+1750*time.Millisecond || *calls != 1 {
					t.Fatal("unbounded process", time.Since(start), e)
				}
				if _, e = os.Stat(receipt); e == nil {
					break
				}
				if limit > 10*time.Second {
					t.Fatal("helper never started", e)
				}
			}
		})
	}
	j, _, calls := fakeMCPJudge(t, "positive")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, e := j.Judge(ctx, candidates("success", "success")); e == nil || *calls != 0 {
		t.Fatal("canceled context launched", e, *calls)
	}
}
func TestMCPJudgeProcessHelper(t *testing.T) {
	if os.Getenv("PEER_JUDGE_HELPER") != "1" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	if mode == "child" {
		// The pipe helper must outlive the latency oracle but not hang a broken WaitDelay mutant.
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	b, e := io.ReadAll(os.Stdin)
	if e != nil {
		os.Exit(17)
	}
	if os.WriteFile(os.Getenv("PEER_JUDGE_RECEIPT"), b, 0600) != nil {
		os.Exit(18)
	}
	switch mode {
	case "positive":
		os.Stdout.Write(mcpReply(`{"winner_index":1,"reasoning":"best"}`))
	case "exact_combined":
		reply := mcpReply(`{"winner_index":1,"reasoning":"exact"}`)
		os.Stdout.Write(reply)
		os.Stderr.Write([]byte(strings.Repeat(" ", MCPJudgeMaxOutputBytes-len(reply))))
	case "malformed":
		os.Stdout.Write(mcpReply(`{"reasoning":"missing"}`))
	case "stdout_overflow":
		os.Stdout.Write([]byte(strings.Repeat("x", MCPJudgeMaxOutputBytes+1)))
	case "stderr_overflow":
		os.Stderr.Write([]byte(strings.Repeat("SECRET", MCPJudgeMaxOutputBytes)))
	case "combined_overflow":
		os.Stdout.Write([]byte(strings.Repeat("x", MCPJudgeMaxOutputBytes/2+1)))
		os.Stderr.Write([]byte(strings.Repeat("y", MCPJudgeMaxOutputBytes/2)))
	case "sleep":
		time.Sleep(time.Hour)
	case "pipe_child":
		cmd := exec.Command(os.Args[0], "-test.run=^TestMCPJudgeProcessHelper$", "--", "child")
		cmd.Env = os.Environ()
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if cmd.Start() != nil {
			os.Exit(19)
		}
		os.WriteFile(os.Getenv("PEER_JUDGE_RECEIPT")+".child", []byte(fmt.Sprint(cmd.Process.Pid)), 0600)
		os.Stdout.Write(mcpReply(`{"winner_index":1,"reasoning":"pipe"}`))
	case "exit":
		fmt.Fprint(os.Stderr, "SECRET provider diagnostics")
		os.Exit(21)
	default:
		os.Exit(22)
	}
	os.Exit(0)
}

func TestMCPJudgeExactInputAndCombinedOutputProcess(t *testing.T) {
	cs := candidates("success", "success")
	cs[0].Response = ""
	cs[1].Response = ""
	prompt, e := mcpJudgePrompt(cs)
	if e != nil {
		t.Fatal(e)
	}
	cs[0].Response = strings.Repeat("x", MCPJudgeMaxPromptBytes-len(prompt))
	j, receipt, calls := fakeMCPJudge(t, "exact_combined")
	winner, reason, e := j.Judge(context.Background(), cs)
	if e != nil || winner != 1 || reason != "exact" || *calls != 1 {
		t.Fatal(winner, reason, e, *calls)
	}
	b, e := os.ReadFile(receipt)
	if e != nil || len(b) != MCPJudgeMaxPromptBytes {
		t.Fatal("whole prompt not delivered", len(b), e)
	}
}

func TestMCPJudgeProcessConfiguration(t *testing.T) {
	for _, parentBounded := range []bool{false, true} {
		j, _, _ := fakeMCPJudge(t, "positive")
		factory := j.commandContext
		var launched *exec.Cmd
		parent := context.Background()
		cancel := func() {}
		if parentBounded {
			parent, cancel = context.WithTimeout(parent, 10*time.Second)
		}
		parentDeadline, _ := parent.Deadline()
		j.commandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 60*time.Second {
				t.Fatal("60 second bound missing", deadline)
			}
			if parentBounded && !deadline.Equal(parentDeadline) {
				t.Fatal("earlier caller deadline lost", deadline, parentDeadline)
			}
			launched = factory(ctx, name, args...)
			return launched
		}
		_, _, e := j.Judge(parent, candidates("success", "success"))
		cancel()
		if e != nil {
			t.Fatal(e)
		}
		if launched.WaitDelay != 100*time.Millisecond || launched.Cancel == nil {
			t.Fatal("missing bounded pipe/cancel configuration", launched.WaitDelay)
		}
	}
}
