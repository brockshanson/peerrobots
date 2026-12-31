package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

const seatNamePattern = "^[a-z][a-z0-9-]{0,31}$"

var askSeatEnum = seats.Default().AskNames()

func validAskSeat(seat string) bool {
	for _, s := range askSeatEnum {
		if seat == s {
			return true
		}
	}
	return false
}

// defaultAskWaitSeconds stays below Codex's 60 s default MCP tool timeout,
// so a Codex host never times out a peer_ask on its own.
const defaultAskWaitSeconds = 45

const maxAskWaitSeconds = 600

const codexToolTimeoutSeconds = 60

// exitAskWaitTimeout is the CLI's exit 6 (exitWaitTimeout): the caller's wait
// ran out and the engagement is still live. It is an answer, not a failure.
const exitAskWaitTimeout = 6

func waitSecondsArg(raw *int, tool string) (int, error) {
	if raw == nil {
		return defaultAskWaitSeconds, nil
	}
	if *raw < 1 || *raw > maxAskWaitSeconds {
		return 0, fmt.Errorf("%s: wait_seconds must be between 1 and %d, got %d", tool, maxAskWaitSeconds, *raw)
	}
	return *raw, nil
}

func waitFlag(seconds int) string { return strconv.Itoa(seconds) + "s" }

var startGrace = 10 * time.Second

var errStillStarting = errors.New("peer is still starting this ask, probably because the disk is slow, and has no id for it yet; it may still run, so look for it with peer_status before asking again")

func (s *Server) startAsk(ctx context.Context, detachArgv []string, wait int) ([]byte, []byte, error) {
	defer s.progressWhile(ctx, "", time.Now())()
	type answer struct {
		out, diag []byte
		err       error
	}
	done := make(chan answer, 1)
	go func() {
		out, diag, err := s.cfg.RunCLI(context.WithoutCancel(ctx), detachArgv)
		done <- answer{out, diag, err}
	}()
	var a answer
	select {
	case a = <-done:
	case <-time.After(time.Duration(wait)*time.Second + startGrace):
		if !s.cancelledByClient(ctx) {
			return nil, nil, errStillStarting
		}
		a = <-done
	}
	return a.out, a.diag, a.err
}

func (s *Server) callTimedAsk(ctx context.Context, detachArgv []string, wait int) *toolResult {
	if s.cfg.RunCLI == nil {
		return errorResult("peer: this server cannot run the peer CLI")
	}
	if !s.notCancelledYet(ctx) {
		return errorResult("peer: cancelled by the client before it started")
	}
	started := time.Now()
	// The latch: the --detach child never sees a cancel (it mints state, and
	// RunCLI's cancel is SIGKILL); one that arrived meanwhile is acted on
	// once the id is back.
	out, diag, err := s.startAsk(ctx, detachArgv, wait)
	if errors.Is(err, errStillStarting) {
		return errorResult("peer_ask: " + err.Error())
	}
	structured, decodeErr := decodeCLIJSON(out)
	id, _ := structured["engagement_id"].(string)
	var bindErr error
	if id != "" {
		bindErr = s.bindEngagementProject(id, CLIDir(ctx))
	}
	if s.cancelledByClient(ctx) {
		if id != "" && decodeErr == nil && err == nil && bindErr == nil {
			s.stopAsk(id)
		}
		return errorResult("peer: cancelled by the client")
	}
	if err != nil || decodeErr != nil {
		if bindErr != nil {
			return errorResult("peer_ask: " + bindErr.Error())
		}
		if decodeErr == nil {
			if text, ok := askFailureText(structured); ok {
				return errorResult(text)
			}
		}
		return detachAskFailureResult(detachArgv, structured, diag, err, decodeErr)
	}
	if id == "" {
		return detachAskFailureResult(detachArgv, structured, diag, fmt.Errorf("the CLI answered without an engagement id"), nil)
	}
	if bindErr != nil {
		return errorResult("peer_ask: " + bindErr.Error())
	}
	budget, hasBudget := structured["budget"]
	s.progress(ctx, fmt.Sprintf("Started engagement %s; waiting up to %ds for the answer.", id, wait))

	remaining := wait - int(time.Since(started)/time.Second)
	if remaining < 1 {
		remaining = 1
	}
	readArgv := []string{"result", id, "--json", "--wait", waitFlag(remaining), "--max-bytes", strconv.Itoa(s.resultPageBytes())}
	stopProgress := s.progressWhile(ctx, id, started)
	pageOut, pageDiag, pageErr := s.cfg.RunCLI(ctx, readArgv)
	stopProgress()
	if s.cancelledByClient(ctx) {
		s.stopAsk(id)
		return errorResult("peer: cancelled by the client")
	}
	page, pageDecodeErr := decodeCLIJSON(pageOut)
	delete(page, "wait")
	if pageErr != nil && exitCode(pageErr) == exitAskWaitTimeout && pageDecodeErr == nil && page["kind"] == "timeout" {
		hint, _ := page["hint"].(string)
		if hint == "" || page["engagement_id"] != id {
			return errorResult("peer_ask: the wait ran out but the CLI returned no engagement id or hint")
		}
		if hasBudget {
			page["budget"] = budget
		}
		return &toolResult{Content: []contentBlock{{Type: "text", Text: hint}}, StructuredContent: page}
	}
	if pageDecodeErr == nil {
		status, _ := page["status"].(string)
		if status != "" && (status != "success" || page["digest_verified"] == false) {
			if text, ok := askFailureText(page); ok {
				return errorResult(text)
			}
		}
	}
	if pageErr != nil || pageDecodeErr != nil {
		return errorResult(fmt.Sprintf("peer_ask: the answer could not be read back; use peer_result id %s (%s)", id, cliFailureText(peerAskTool.Name, readArgv, page, pageDiag, fmt.Errorf("%v", firstErr(pageErr, pageDecodeErr)))))
	}
	if hasBudget {
		page["budget"] = budget
	}
	s.progress(ctx, fmt.Sprintf("Engagement %s finished after %s; returning its answer.", id, time.Since(started).Round(time.Second)))
	if _, has := page["response_text"].(string); !has {
		return &toolResult{Content: []contentBlock{{Type: "text", Text: metadataText(page)}}, StructuredContent: page}
	}
	text, terr := s.answerTextFromResult(page)
	if terr != nil {
		return errorResult("peer_ask: " + terr.Error())
	}
	return withLinks(&toolResult{Content: []contentBlock{{Type: "text", Text: text}}, StructuredContent: page}, resultLinks(page))
}

// CancelAsk stops one ask turn the way an operator's `peer ask kill <id>`
// does, and is the function MCP Tasks' tasks/cancel will call, so Tasks
// becomes an adapter rather than a migration. It runs under its own
// context: nothing a client or the server's shutdown does may interrupt a
// kill that has started. A turn that already finished is a no-op.
func (s *Server) CancelAsk(id string) (map[string]interface{}, error) {
	if s.cfg.RunCLI == nil {
		return nil, fmt.Errorf("peer: this server cannot run the peer CLI")
	}
	dir, err := s.resolveProjectForID(id)
	if err != nil {
		return nil, err
	}
	out, diag, err := s.cfg.RunCLI(withCLIDir(context.Background(), dir), []string{"ask", "kill", id, "--json"})
	structured, decodeErr := decodeCLIJSON(out)
	if err != nil || decodeErr != nil {
		return structured, fmt.Errorf("peer ask kill %s: %s", id, cliFailureText(peerAskTool.Name, []string{"ask", "kill", id, "--json"}, structured, diag, firstErr(err, decodeErr)))
	}
	return structured, nil
}

const stopAskAttempts = 3

var stopAskPause = time.Second

// stopAsk is CancelAsk for a client that no longer reads the answer.
func (s *Server) stopAsk(id string) {
	var err error
	for attempt := range stopAskAttempts {
		if attempt > 0 {
			time.Sleep(stopAskPause)
		}
		if _, err = s.CancelAsk(id); err == nil {
			return
		}
	}
	fmt.Fprintf(s.cfg.Stderr, "peer mcp-serve: could not stop %s; run peer ask kill %s: %v\n", id, id, err)
}

func askFailureText(structured map[string]interface{}) (string, bool) {
	id, _ := structured["engagement_id"].(string)
	status, _ := structured["status"].(string)
	if id == "" || status == "" {
		return "", false
	}
	seat, _ := structured["seat"].(string)
	if status == "success" && structured["digest_verified"] == false {
		return fmt.Sprintf("peer_ask: stored answer failed its digest check (engagement=%s seat=%s; recover recorded facts with peer_result id %s metadata_only: true)", id, seat, id), true
	}
	code, msg := "unknown", "no error detail captured"
	if e, ok := structured["error"].(map[string]interface{}); ok {
		if c, ok := e["code"].(string); ok && c != "" {
			code = c
		}
		if m, ok := e["message"].(string); ok && m != "" {
			msg = m
		}
	}
	return fmt.Sprintf("peer_ask: %s: %s (engagement=%s seat=%s status=%s)", code, msg, id, seat, status), true
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
