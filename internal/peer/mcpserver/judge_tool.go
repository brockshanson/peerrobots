package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const peerJudgeOutputSchemaRef = schemaIDPrefix + "peer-judge-output.v1.json"

var peerJudgeTool = tool{
	Name:         "peer_judge",
	Title:        "Check a peer's answer",
	Description:  "Have another agent check a saved answer. It gets the original request, the answer and the original attachments, works under the same limits as peer_ask, and returns verdict accept, revise or reject with a result for each claim. Spends that agent's quota. The verdict is one agent's opinion: read the reasons before acting on it. Verdicts, hires and running asks cannot be judged.",
	Annotations:  map[string]bool{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": true},
	OutputSchema: cliOutputSchema(peerJudgeOutputSchemaRef),
	InputSchema: map[string]interface{}{"type": "object", "required": []string{"id"}, "properties": map[string]interface{}{
		"id":           map[string]interface{}{"type": "string", "minLength": 1, "description": "Engagement id of the answer to check."},
		"seat":         map[string]interface{}{"type": "string", "pattern": seatNamePattern, "description": "Who judges. Default: the first ready agent from another vendor than the answer's."},
		"model":        map[string]interface{}{"type": "string", "minLength": 1, "description": `Model for this call. Needs "seat".`},
		"criteria":     map[string]interface{}{"type": "string", "minLength": 1, "description": "Path to a text file with what to judge by, instead of the built-in rubric."},
		"detach":       map[string]interface{}{"type": "boolean", "description": "Return the judge's id at once; read the verdict with peer_result."},
		"wait_seconds": map[string]interface{}{"type": "integer", "minimum": 1, "maximum": maxAskWaitSeconds, "description": fmt.Sprintf("How long to wait for the verdict, default %d. The judge keeps running after that.", defaultAskWaitSeconds)},
	}, "additionalProperties": false},
}

type judgeToolArgs struct {
	ID          string `json:"id"`
	Seat        string `json:"seat"`
	Model       string `json:"model"`
	Criteria    string `json:"criteria"`
	Detach      bool   `json:"detach"`
	WaitSeconds *int   `json:"wait_seconds"`
}

func (a judgeToolArgs) argv() ([]string, error) {
	switch {
	case a.ID == "" || strings.HasPrefix(a.ID, "-"):
		return nil, errors.New(`"id" must be an engagement id`)
	case a.Seat != "" && !validAskSeat(a.Seat):
		return nil, fmt.Errorf("seat must be one of %s, got %q", strings.Join(askSeatEnum, ", "), a.Seat)
	case a.Model != "" && a.Seat == "":
		return nil, errors.New(`"model" needs "seat"`)
	case a.Detach && a.WaitSeconds != nil:
		return nil, errors.New("wait_seconds has no meaning with detach=true")
	}
	argv := []string{"judge", a.ID}
	if a.Seat != "" {
		seat := a.Seat
		if a.Model != "" {
			seat += "@" + a.Model
		}
		argv = append(argv, seat)
	}
	argv = append(argv, "--detach", "--json")
	if a.Criteria != "" {
		argv = append(argv, "--criteria="+expandHome(a.Criteria))
	}
	return argv, nil
}

func (s *Server) callPeerJudge(ctx context.Context, raw json.RawMessage, dir string) *toolResult {
	fail := func(err error) *toolResult { return errorResult(peerJudgeTool.Name + ": " + err.Error()) }
	var args judgeToolArgs
	if err := decodeStrict(raw, &args); err != nil {
		return fail(fmt.Errorf("invalid arguments: %v", err))
	}
	argv, err := args.argv()
	if err != nil {
		return fail(err)
	}
	wait, err := waitSecondsArg(args.WaitSeconds, peerJudgeTool.Name)
	if err != nil {
		return errorResult(err.Error())
	}
	var paths []string
	if args.Criteria != "" {
		paths = []string{expandHome(args.Criteria)}
	}
	if denied := deniedStartResult(peerJudgeTool.Name, dir, paths); denied != nil {
		return denied
	}
	if args.Criteria != "" {
		checked, err := s.freezeAttachments([]string{args.Criteria}, dir)
		if err != nil {
			return fail(errors.New("criteria refused: " + strings.Replace(err.Error(), "attachment 1", "criteria", 1)))
		}
		temp, err := os.MkdirTemp("", "peer-judge-")
		if err != nil {
			return fail(err)
		}
		defer func() { _ = os.RemoveAll(temp) }()
		file := filepath.Join(temp, "criteria.txt")
		if err := os.WriteFile(file, checked[0].Data(), 0o600); err != nil {
			return fail(err)
		}
		argv[len(argv)-1] = "--criteria=" + file
	}
	if s.cfg.RunCLI == nil {
		return errorResult("peer: this server cannot run the peer CLI")
	}
	if !s.notCancelledYet(ctx) {
		return errorResult("peer: cancelled by the client before it started")
	}
	started := time.Now()
	out, diag, err := s.cfg.RunCLI(context.WithoutCancel(ctx), argv)
	structured, decodeErr := decodeCLIJSON(out)
	id, _ := structured["engagement_id"].(string)
	launched := err == nil && decodeErr == nil && id != "" && structured["status"] == nil
	if s.cancelledByClient(ctx) {
		if launched {
			s.stopAsk(id)
		}
		return errorResult("peer: cancelled by the client")
	}
	if !launched {
		if text, ok := askFailureText(structured); ok {
			return errorResult(judgeText(text))
		}
		text := cliFailureText(peerJudgeTool.Name, argv, structured, diag, firstErr(err, decodeErr, errors.New("no engagement id")))
		if askErrorCode(structured) == "" {
			text += " (the judge may have started; check peer_status with all=true before trying again)"
		}
		return errorResult(text)
	}
	if args.Detach {
		return &toolResult{Content: []contentBlock{{Type: "text", Text: fmt.Sprintf("judge %s started; use peer_status to check it and peer_result to read the verdict.", id)}}, StructuredContent: structured}
	}
	return s.awaitJudge(ctx, id, started, wait)
}

func judgeText(text string) string {
	return strings.Replace(text, peerAskTool.Name+":", peerJudgeTool.Name+":", 1)
}

func (s *Server) awaitJudge(ctx context.Context, id string, started time.Time, wait int) *toolResult {
	s.progress(ctx, fmt.Sprintf("Started judge %s; waiting up to %ds for the verdict.", id, wait))
	argv := []string{"result", id, "--json", "--wait", waitFlag(max(wait-int(time.Since(started)/time.Second), 1))}
	stop := s.progressWhile(ctx, id, started)
	out, diag, err := s.cfg.RunCLI(ctx, argv)
	stop()
	if s.cancelledByClient(ctx) {
		s.stopAsk(id)
		return errorResult("peer: cancelled by the client")
	}
	page, decodeErr := decodeCLIJSON(out)
	if hint, _ := page["hint"].(string); exitCode(err) == exitAskWaitTimeout && page["kind"] == "timeout" && hint != "" {
		return &toolResult{Content: []contentBlock{{Type: "text", Text: hint}}, StructuredContent: page}
	}
	doc, _ := page["judge"].(map[string]interface{})
	reply, hasReply := page["response_text"].(string)
	if decodeErr != nil || doc == nil || !hasReply {
		if text, ok := askFailureText(page); ok && page["status"] != "success" {
			return errorResult(judgeText(text))
		}
		return errorResult(fmt.Sprintf("peer_judge: the verdict could not be read back; use peer_result id %s (%s)", id, cliFailureText(peerJudgeTool.Name, argv, page, diag, firstErr(err, decodeErr, errors.New("no verdict in the result")))))
	}
	doc["response_text"] = reply
	if steps, ok := page["next_steps"]; ok {
		doc["next_steps"] = steps
	}
	text, err := s.answerTextFromResult(page)
	if err != nil {
		return errorResult("peer_judge: " + err.Error())
	}
	return withLinks(&toolResult{Content: []contentBlock{{Type: "text", Text: verdictHeadline(doc) + "\n\n" + text}}, StructuredContent: doc}, resultLinks(page))
}

func verdictHeadline(doc map[string]interface{}) string {
	if doc["status"] != "parsed" {
		why := "the judge gave no answer"
		if doc["status"] == "unparseable" {
			why = "the judge's reply is not in the form peer asked for"
		}
		return "No verdict: " + why + ". Do not read this as an accept."
	}
	return fmt.Sprintf("Verdict: %v (%v confidence).", doc["verdict"], doc["confidence"])
}
