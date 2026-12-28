package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const MCPJudgeTimeout = 60 * time.Second
const MCPJudgeMaxPromptBytes = 2 << 20
const MCPJudgeMaxOutputBytes = 256 << 10
const MCPJudgeWaitDelay = 100 * time.Millisecond

// MCPJudgeError contains only a bounded classification, never provider output.
// It is a mechanical gate failure, not a durable authority or reservation check.
type MCPJudgeError struct{ Code string }

func (e *MCPJudgeError) Error() string { return "gate: MCP judge " + e.Code }
func judgeFailure(code string) error   { return &MCPJudgeError{Code: code} }

// MCPClaudeJudge implements the bounded subprocess component only. A future
// reserved-judge wrapper must establish durable authority before calling it.
// No production hire path constructs this adapter yet.
type MCPClaudeJudge struct {
	Model          string
	commandContext func(context.Context, string, ...string) *exec.Cmd
}

var _ Judge = MCPClaudeJudge{}

func ValidateMCPJudgeCandidates(cs []Candidate) error { _, e := mcpJudgePrompt(cs); return e }

func mcpJudgePrompt(candidates []Candidate) (string, error) {
	var b strings.Builder
	put := func(s string) bool {
		if len(s) > MCPJudgeMaxPromptBytes-b.Len() {
			return false
		}
		b.WriteString(s)
		return true
	}
	if !put("You are judging a competing hire: N peer agents were given the identical brief, independently. Pick the single best response. Reply with ONLY a JSON object: {\"winner_index\": <0-based int>, \"reasoning\": \"<one sentence>\"}.\n\n") {
		return "", judgeFailure("input_too_large")
	}
	for i, c := range candidates {
		// Write caller-owned strings separately: formatting a giant response before
		// checking its size would defeat the allocation boundary.
		for _, s := range []string{fmt.Sprintf("--- candidate %d (seat=", i), c.Seat, ", status=", c.Status, ") ---\n", c.Response, "\n\n"} {
			if !put(s) {
				return "", judgeFailure("input_too_large")
			}
		}
	}
	return b.String(), nil
}

type judgeCapture struct {
	mu       sync.Mutex
	total    int
	overflow bool
	stdout   bytes.Buffer
	cancel   context.CancelFunc
}
type judgeCaptureWriter struct {
	capture *judgeCapture
	stdout  bool
}

func (w judgeCaptureWriter) Write(p []byte) (int, error) {
	b := w.capture
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.overflow {
		return len(p), nil
	}
	if len(p) > MCPJudgeMaxOutputBytes-b.total {
		b.overflow = true
		b.cancel()
		return len(p), nil
	}
	b.total += len(p)
	if w.stdout {
		b.stdout.Write(p)
	}
	return len(p), nil
}
func (j MCPClaudeJudge) Judge(parent context.Context, candidates []Candidate) (int, string, error) {
	if len(candidates) == 0 {
		return 0, "", judgeFailure("invalid_candidates")
	}
	if parent.Err() != nil {
		return 0, "", judgeFailure("canceled")
	}
	ctx, cancel := context.WithTimeout(parent, MCPJudgeTimeout)
	defer cancel()
	prompt, err := mcpJudgePrompt(candidates)
	if err != nil {
		return 0, "", err
	}
	if ctx.Err() != nil {
		return 0, "", judgeFailure("canceled")
	}
	model := j.Model
	if model == "" {
		model = "sonnet"
	}
	env, err := claude.JudgeEnv(os.Environ())
	if err != nil {
		return 0, "", judgeFailure("env_unverified")
	}
	dir, err := os.MkdirTemp("", "peer-judge-")
	if err != nil {
		return 0, "", judgeFailure("start_failed")
	}
	defer os.RemoveAll(dir)
	command := j.commandContext
	if command == nil {
		command = winshim.CommandContext
	}
	// Prompt goes through stdin, avoiding OS argv limits and shell interpretation.
	cmd := command(ctx, "claude", judgeArgs(model)...)
	cmd.Dir = dir
	if cmd.Env == nil {
		cmd.Env = env
	}
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = MCPJudgeWaitDelay
	capture := &judgeCapture{cancel: cancel}
	cmd.Stdout = judgeCaptureWriter{capture, true}
	cmd.Stderr = judgeCaptureWriter{capture, false}
	process := prepareMCPJudgeProcess(cmd)
	defer process.release()
	if err = process.start(); err != nil {
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = process.kill()
			_ = cmd.Wait()
		}
		if ctx.Err() != nil {
			return 0, "", judgeFailure("canceled")
		}
		return 0, "", judgeFailure("start_failed")
	}
	err = cmd.Wait()
	// Wait joins both pipe-copy goroutines; their shared budget is now stable.
	if capture.overflow {
		return 0, "", judgeFailure("output_too_large")
	}
	if ctx.Err() != nil {
		return 0, "", judgeFailure("canceled")
	}
	if err != nil {
		return 0, "", judgeFailure("process_failed")
	}
	return parseMCPJudgeReply(capture.stdout.Bytes(), len(candidates))
}

// judgeObject rejects duplicate keys and trailing values before any selection.
// Outer metadata is allowed; the nested decision has an exact key set.
func judgeObject(data []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	token, e := d.Token()
	if e != nil || token != json.Delim('{') {
		return nil, errors.New("object required")
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		token, e = d.Token()
		if e != nil {
			return nil, e
		}
		key, ok := token.(string)
		if !ok {
			return nil, errors.New("key required")
		}
		if _, ok = fields[key]; ok {
			return nil, errors.New("duplicate key")
		}
		var raw json.RawMessage
		if e = d.Decode(&raw); e != nil {
			return nil, e
		}
		fields[key] = raw
	}
	if _, e = d.Token(); e != nil {
		return nil, e
	}
	var extra interface{}
	if d.Decode(&extra) != io.EOF {
		return nil, errors.New("trailing value")
	}
	return fields, nil
}
func parseMCPJudgeReply(reply []byte, count int) (int, string, error) {
	invalid := func() (int, string, error) { return 0, "", judgeFailure("invalid_reply") }
	if len(reply) > MCPJudgeMaxOutputBytes || !utf8.Valid(reply) || count < 1 {
		return invalid()
	}
	outer, e := judgeObject(judgeEnvelope(reply))
	if e != nil {
		return invalid()
	}
	if raw, ok := outer["is_error"]; ok {
		var failed *bool
		if json.Unmarshal(raw, &failed) != nil || failed == nil || *failed {
			return invalid()
		}
	}
	var result *string
	if json.Unmarshal(outer["result"], &result) != nil || result == nil {
		return invalid()
	}
	body := strings.TrimSpace(*result)
	if strings.HasPrefix(body, "```") {
		line, rest, ok := strings.Cut(body, "\n")
		if !ok || (line != "```" && line != "```json") || !strings.HasSuffix(rest, "```") {
			return invalid()
		}
		body = strings.TrimSpace(strings.TrimSuffix(rest, "```"))
	}
	fields, e := judgeObject([]byte(body))
	if e != nil || len(fields) != 2 {
		return invalid()
	}
	var winner *int
	var reasoning *string
	if json.Unmarshal(fields["winner_index"], &winner) != nil || winner == nil || *winner < 0 || *winner >= count {
		return invalid()
	}
	if json.Unmarshal(fields["reasoning"], &reasoning) != nil || reasoning == nil || strings.TrimSpace(*reasoning) == "" || len(*reasoning) > MCPJudgeMaxOutputBytes {
		return invalid()
	}
	return *winner, *reasoning, nil
}
