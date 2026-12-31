// Package gate picks a winner among competing hire voices. delegation-surface.md
// §4 explicitly leaves open whether the judge is a `claude --print`
// subprocess or a structured subagent — "orthogonal to which entry point a
// session reaches for" — so this package defines the seam (the Judge
// interface) and ships one deterministic, dependency-free default plus one
// real LLM-backed implementation, rather than deciding that open question.
package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

// Candidate is one hire voice's outcome, reduced to what a judge needs.
type Candidate struct {
	EngagementID string
	Seat         string
	Status       string
	Response     string
	Brief        string
	Changes      string
	ChangesRead  bool
	ChangesCut   bool
}

// Decision names the winner and records why, so it can be printed and
// logged without re-deriving the reasoning later.
type Decision struct {
	WinnerIndex int
	Reasoning   string
	Source      string
	Read        string
}

const (
	SourceClaude = "claude-judge"
	SourceAgent  = "agent-judge"
)

const JudgeTimeout = 10 * time.Minute

var ErrNoneFinished = errors.New("no copy finished, so there is no winner")

// Judge compares candidates and returns the winning index.
type Judge interface {
	Judge(ctx context.Context, candidates []Candidate) (winnerIndex int, reasoning string, err error)
}

// Pick applies the cheap deterministic cases first (nothing to adjudicate
// when at most one candidate succeeded) and only calls judge when a real
// choice exists between two-or-more successful outputs. judge may be nil —
// in that case a multi-success tie is broken by preferring the first
// successful candidate, labeled honestly as a fallback rather than a
// judged decision.
func Pick(ctx context.Context, candidates []Candidate, judge Judge) (Decision, error) {
	if len(candidates) == 0 {
		return Decision{}, fmt.Errorf("gate: no candidates to pick from")
	}
	if len(candidates) == 1 {
		return Decision{WinnerIndex: 0, Reasoning: "only one voice ran", Source: "single-success"}, nil
	}

	var successIdx []int
	for i, c := range candidates {
		if c.Status == "success" {
			successIdx = append(successIdx, i)
		}
	}

	switch len(successIdx) {
	case 0:
		return Decision{}, ErrNoneFinished
	case 1:
		return Decision{WinnerIndex: successIdx[0], Reasoning: "exactly one voice succeeded", Source: "single-success"}, nil
	}

	if judge == nil {
		return Decision{WinnerIndex: successIdx[0], Reasoning: "multiple voices succeeded and no judge was configured; defaulting to the first successful voice", Source: "no-success-fallback"}, nil
	}
	winner, reasoning, err := judge.Judge(ctx, candidates)
	if err != nil {
		return Decision{}, fmt.Errorf("gate: judge: %w", err)
	}
	if winner < 0 || winner >= len(candidates) {
		return Decision{}, fmt.Errorf("gate: judge returned out-of-range winner index %d for %d candidates", winner, len(candidates))
	}
	if candidates[winner].Status != "success" {
		return Decision{}, fmt.Errorf("gate: judge picked %s, which did not finish", candidates[winner].EngagementID)
	}
	decision := Decision{WinnerIndex: winner, Reasoning: reasoning, Source: SourceClaude, Read: ReadReports}
	if named, ok := judge.(interface{ Source() string }); ok {
		decision.Source = named.Source()
	}
	if reader, ok := judge.(Reader); ok {
		decision.Read = reader.Read(candidates)
	}
	return decision, nil
}

// Reader is a judge that can say how much of the candidates it was shown.
type Reader interface{ Read([]Candidate) string }

// ClaudeJudge asks `claude --print` for a verdict. It starts in an empty
// folder with no tools, hooks, settings files or MCP servers, because the
// project may carry its own and they would run with the user's rights. A
// managed verbose setting can still turn the reply into a list of records.
type ClaudeJudge struct {
	Model string
}

func withIgnoredToken(reasoning string, err error) (string, error) {
	ignored := claude.IgnoredSetupToken(os.Environ())
	switch {
	case ignored == "":
		return reasoning, err
	case err != nil:
		return reasoning, fmt.Errorf("%w (%s)", err, ignored)
	}
	return "(" + ignored + ".) " + reasoning, nil
}

// DefaultJudgeModel judges a hire's attempts when nobody names a model.
const DefaultJudgeModel = "sonnet"

func (j ClaudeJudge) Judge(ctx context.Context, candidates []Candidate) (winner int, reasoning string, err error) {
	defer func() { reasoning, err = withIgnoredToken(reasoning, err) }()
	model := j.Model
	if model == "" {
		model = DefaultJudgeModel
	}
	prompt, _ := Prompt(candidates, judgePromptBytes)

	env, err := claude.JudgeEnv(os.Environ())
	if err != nil {
		return 0, "", fmt.Errorf("claude --print judge: refusing to spawn: %w", err)
	}
	dir, err := os.MkdirTemp("", "peer-judge-")
	if err != nil {
		return 0, "", fmt.Errorf("claude --print judge: private folder: %w", err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, JudgeTimeout)
	defer cancel()
	cmd := winshim.CommandContext(ctx, "claude", judgeArgs(model)...)
	cmd.Env = env
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, "", fmt.Errorf("claude --print judge: %w: %s", err, judgeReason(claude.HideSetupToken(stdout.Bytes(), env), string(claude.HideSetupToken(stderr.Bytes(), env))))
	}

	return parseJudgeReply(claude.HideSetupToken(stdout.Bytes(), env))
}

func (ClaudeJudge) Read(cs []Candidate) string {
	_, read := Prompt(cs, judgePromptBytes)
	return read
}

func judgeArgs(model string) []string {
	return []string{"--print", "--model", model, "--output-format", "json", "--tools=", "--disallowedTools=mcp__*", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--restricted", "--no-session-persistence"}
}

func judgeEnvelope(reply []byte) []byte {
	var records []json.RawMessage
	if json.Unmarshal(reply, &records) != nil {
		return reply
	}
	for i := len(records) - 1; i >= 0; i-- {
		var record struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(records[i], &record) == nil && record.Type == "result" {
			return records[i]
		}
	}
	return reply
}

func judgeReason(reply []byte, stderr string) string {
	var envelope struct {
		Result string `json:"result"`
	}
	reason := stderr
	if json.Unmarshal(judgeEnvelope(reply), &envelope) == nil && strings.TrimSpace(envelope.Result) != "" {
		reason = envelope.Result
	}
	reason = strings.TrimSpace(string(driver.RedactVendorLog([]byte(reason))))
	if runes := []rune(reason); len(runes) > 500 {
		reason = string(runes[:500]) + "..."
	}
	return reason
}

func parseJudgeReply(reply []byte) (int, string, error) {
	var envelope struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(judgeEnvelope(reply), &envelope); err != nil {
		return 0, "", fmt.Errorf("claude --print judge: unparseable envelope: %w", err)
	}
	return parseDecision(envelope.Result)
}

func parseDecision(text string) (int, string, error) {
	var decision struct {
		WinnerIndex *int   `json:"winner_index"`
		Reasoning   string `json:"reasoning"`
	}
	// The model's reply is itself JSON, inside the `result` field — strip
	// any fenced-code-block wrapping before parsing.
	body := strings.TrimSpace(text)
	if strings.HasPrefix(body, "```") {
		if newline := strings.IndexByte(body, '\n'); newline >= 0 {
			body = body[newline+1:]
		}
		if end := strings.LastIndex(body, "```"); end >= 0 && strings.TrimSpace(body[end+3:]) == "" {
			body = body[:end]
		}
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(body)), &decision); err != nil {
		return 0, "", fmt.Errorf("judge: unparseable decision %q: %w", body, err)
	}
	if decision.WinnerIndex == nil {
		return 0, "", fmt.Errorf("judge: the reply names no winner: %q", body)
	}
	if *decision.WinnerIndex < 0 {
		return 0, "", fmt.Errorf("judge: negative winner index %d", *decision.WinnerIndex)
	}
	return *decision.WinnerIndex, decision.Reasoning, nil
}

// ParseAnswer reads a verdict from an agent that may write prose around it. Two
// different verdicts are no answer, because one may be quoted from an attempt.
func ParseAnswer(text string) (int, string, error) {
	winner, reasoning, err := parseDecision(text)
	if err == nil {
		return winner, reasoning, nil
	}
	found := false
	for at, c := range text {
		if c != '{' {
			continue
		}
		var object json.RawMessage
		if json.NewDecoder(strings.NewReader(text[at:])).Decode(&object) != nil {
			continue
		}
		w, r, inner := parseDecision(string(object))
		if inner != nil {
			continue
		}
		if found && w != winner {
			return 0, "", errors.New("judge: the reply names two different winners")
		}
		winner, reasoning, err, found = w, r, nil, true
	}
	return winner, reasoning, err
}
