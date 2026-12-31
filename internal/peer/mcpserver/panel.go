package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

type panelVoiceArg struct {
	Seat    string `json:"seat"`
	Persona string `json:"persona"`
	Role    string `json:"role"`
}

const (
	minPanelVoices     = 2
	maxPanelVoices     = 64
	maxPanelPersonaLen = 2048
)

func panelVoiceArgv(voices []panelVoiceArg) ([]string, error) {
	if len(voices) < minPanelVoices || len(voices) > maxPanelVoices {
		return nil, fmt.Errorf("a panel takes %d to %d voices, got %d", minPanelVoices, maxPanelVoices, len(voices))
	}
	seen := map[string]bool{}
	argv := make([]string, 0, 2*len(voices))
	for i := range voices {
		voices[i].Seat = seats.Canonical(voices[i].Seat)
		v := voices[i]
		if !validAskSeat(v.Seat) {
			return nil, fmt.Errorf("voice %d: seat must be one of %s, got %q", i, strings.Join(askSeatEnum, ", "), v.Seat)
		}
		if len(v.Persona) > maxPanelPersonaLen || strings.ContainsAny(v.Persona, "\x00\n\r") {
			return nil, fmt.Errorf("voice %d: persona must be one line of at most %d bytes", i, maxPanelPersonaLen)
		}
		if v.Role != "" {
			if v.Persona != "" {
				return nil, fmt.Errorf("voice %d: give persona or role, not both", i)
			}
			if !role.ValidName(v.Role) {
				return nil, fmt.Errorf("voice %d: %q is not a role name", i, v.Role)
			}
			v.Persona = "@" + v.Role
		} else if strings.HasPrefix(v.Persona, "@") {
			return nil, fmt.Errorf("voice %d: a persona may not start with @; name a role with role", i)
		}
		key := v.Seat + "\x00" + v.Persona
		if seen[key] {
			return nil, fmt.Errorf("voice %d repeats agent %q with the same persona", i, v.Seat)
		}
		seen[key] = true
		spec := v.Seat
		if v.Persona != "" {
			spec += ":" + v.Persona
		}
		argv = append(argv, "--voice", spec)
	}
	return argv, nil
}

func panelIDs(panel map[string]interface{}) (string, []string) {
	parent, _ := panel["parent_engagement_id"].(string)
	var ids []string
	voices, _ := panel["voices"].([]interface{})
	for _, raw := range voices {
		if v, ok := raw.(map[string]interface{}); ok {
			if id, _ := v["engagement_id"].(string); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return parent, ids
}

func (s *Server) cancelPanel(ids []string) {
	var stops sync.WaitGroup
	for _, id := range ids {
		stops.Go(func() { s.stopAsk(id) })
	}
	stops.Wait()
}

func (s *Server) callPanelAsk(ctx context.Context, detachArgv []string, detach bool, wait int) *toolResult {
	if s.cfg.RunCLI == nil {
		return errorResult("peer: this server cannot run the peer CLI")
	}
	if !s.notCancelledYet(ctx) {
		return errorResult("peer: cancelled by the client before it started")
	}
	started := time.Now()
	out, diag, err := s.startAsk(ctx, detachArgv, wait)
	if errors.Is(err, errStillStarting) {
		return errorResult("peer_ask: " + err.Error())
	}
	panel, decodeErr := decodeCLIJSON(out)
	parent, ids := panelIDs(panel)
	bindErr := s.bindEngagementProjects(append([]string{parent}, ids...), CLIDir(ctx))
	if s.cancelledByClient(ctx) {
		if bindErr == nil {
			s.cancelPanel(ids)
		}
		return errorResult("peer: cancelled by the client")
	}
	if decodeErr != nil || parent == "" {
		if decodeErr == nil {
			if text, ok := askFailureText(panel); ok {
				return errorResult(text)
			}
		}
		return detachAskFailureResult(detachArgv, panel, diag, firstErr(err, decodeErr, fmt.Errorf("no panel object")), decodeErr)
	}
	if bindErr != nil {
		return errorResult("peer_ask: " + bindErr.Error())
	}
	if err != nil {
		return panelAdmissionFailureResult(detachArgv, panel, diag, err)
	}
	if detach {
		return panelResult(s, panel, false)
	}
	s.progress(ctx, fmt.Sprintf("Started panel %s with %d voices; waiting up to %ds.", parent, len(ids), wait))
	remaining := wait - int(time.Since(started)/time.Second)
	if remaining < 1 {
		remaining = 1
	}
	stopProgress := s.progressWhile(ctx, parent, started)
	_, _, waitErr := s.cfg.RunCLI(ctx, []string{"wait", parent, "--json", "--timeout", waitFlag(remaining)})
	stopProgress()
	if s.cancelledByClient(ctx) {
		s.cancelPanel(ids)
		return errorResult("peer: cancelled by the client")
	}
	if waitErr != nil && exitCode(waitErr) != exitAskWaitTimeout {
		return errorResult(fmt.Sprintf("peer_ask: waiting on panel %s failed: %v; read it with peer_result id %s", parent, waitErr, parent))
	}
	readArgv := []string{"result", parent, "--json"}
	pageOut, pageDiag, pageErr := s.cfg.RunCLI(ctx, readArgv)
	read, readDecodeErr := decodeCLIJSON(pageOut)
	if readDecodeErr != nil || read["parent_engagement_id"] != parent {
		return errorResult(fmt.Sprintf("peer_ask: panel %s could not be read back; use peer_result id %s (%s)", parent, parent, cliFailureText(peerAskTool.Name, readArgv, read, pageDiag, firstErr(pageErr, readDecodeErr, fmt.Errorf("not a panel object")))))
	}
	s.progress(ctx, fmt.Sprintf("Panel %s read after %s.", parent, time.Since(started).Round(time.Second)))
	return panelResult(s, read, false)
}

func panelAdmissionFailureResult(args []string, panel map[string]interface{}, diag []byte, runErr error) *toolResult {
	parent, _ := panel["parent_engagement_id"].(string)
	failure := make(map[string]interface{}, len(panel)+1)
	for key, value := range panel {
		failure[key] = value
	}
	failure["engagement_id"] = parent
	res := detachAskFailureResult(args, failure, diag, runErr, nil)
	if receipt, ok := res.StructuredContent.(map[string]interface{}); ok {
		receipt["parent_engagement_id"] = parent
		receipt["panel"] = panel
	}
	return res
}

func panelResult(s *Server, panel map[string]interface{}, unstarted bool) *toolResult {
	voices, _ := panel["voices"].([]interface{})
	parent, _ := panel["parent_engagement_id"].(string)
	if panel["synthesis"] != nil {
		return errorResult("Read the panel and its synthesis with peer result " + parent)
	}
	for _, raw := range voices {
		v, _ := raw.(map[string]interface{})
		if v["origin"] == "external_file" || v["external_text"] != nil {
			return errorResult("Read the panel and its external answers with peer result " + parent)
		}
	}
	total, _ := panel["total"].(map[string]interface{})
	answered, _ := total["answered"].(float64)
	running, _ := total["running"].(float64)
	isError := unstarted || (answered == 0 && running == 0)
	res := &toolResult{Content: []contentBlock{{Type: "text", Text: panelText(panel, s.outputBudgetBytes())}}, StructuredContent: panel, IsError: isError}
	return withLinks(res, panelLinks(panel))
}

// panelText renders each voice's answer in order, then the total, inside the
// host's byte budget. Each voice gets an equal share; one cut short says so
// and names the peer_result call that reads it whole.
func panelText(panel map[string]interface{}, budget int) string {
	parent, _ := panel["parent_engagement_id"].(string)
	state, _ := panel["state"].(string)
	voices, _ := panel["voices"].([]interface{})
	var b strings.Builder
	fmt.Fprintf(&b, "Panel %s · %d voices · %s\n", parent, len(voices), state)
	b.WriteString(TrustLabelProviderAuthored + "\n")
	share := budget / 2
	if len(voices) > 0 {
		share = share / len(voices)
	}
	for _, raw := range voices {
		v, _ := raw.(map[string]interface{})
		index, _ := v["voice"].(float64)
		seat, _ := v["seat"].(string)
		status, _ := v["status"].(string)
		id, _ := v["engagement_id"].(string)
		label := seat
		if p, ok := v["persona"].(string); ok && p != "" {
			label += " · " + p
		}
		fmt.Fprintf(&b, "\n[%d] %s · %s · %s\n", int(index), label, status, id)
		result, _ := v["result"].(map[string]interface{})
		if facts := receiptFactsFromStructured(result); len(facts.honor)+len(facts.warnings) > 0 {
			fmt.Fprintf(&b, "Fence: %s.\n", facts.fenceText())
		}
		failure, _ := result["error"].(map[string]interface{})
		if failure == nil {
			failure, _ = v["error"].(map[string]interface{})
		}
		if message, _ := failure["message"].(string); message != "" {
			b.WriteString(mcpAdvice(message) + "\n")
		}
		if text, ok := result["response_text"].(string); ok {
			kept, cut, _ := truncateBody(text, share, "peer_result id "+id, share/bytesPerTokenFloor)
			b.WriteString("\n" + kept + "\n")
			if cut != "" {
				fmt.Fprintf(&b, "%s Read this voice whole with peer_result id %s.\n", cut, id)
			}
		}
	}
	if total, ok := panel["total"].(map[string]interface{}); ok {
		answered, _ := total["answered"].(float64)
		running, _ := total["running"].(float64)
		failed, _ := total["failed"].(float64)
		fmt.Fprintf(&b, "\nTotal: %d answered, %d running, %d failed. %s\n", int(answered), int(running), int(failed), panelTokenText(total))
	}
	if hint, _ := panel["hint"].(string); hint != "" {
		b.WriteString(mcpAdvice(hint))
	}
	return b.String()
}

func panelTokenText(total map[string]interface{}) string {
	tokens, _ := total["tokens"].(map[string]interface{})
	count := func(k string) string {
		if v, ok := tokens[k].(float64); ok {
			return strconv.FormatInt(int64(v), 10)
		}
		return "unavailable"
	}
	text := "Tokens: " + count("input") + " in, " + count("output") + " out"
	if complete, _ := tokens["complete"].(bool); !complete {
		text += " (not every voice reported usage)"
	}
	basis, _ := total["cost_basis"].(string)
	switch {
	case has(total, "charged_micros"):
		text += fmt.Sprintf(". Cost: $%.4f charged (%s).", total["charged_micros"].(float64)/1e6, basis)
	case has(total, "list_equivalent_micros"):
		text += fmt.Sprintf(". Cost: $%.4f list-equivalent, never a charge (%s).", total["list_equivalent_micros"].(float64)/1e6, basis)
	default:
		text += ". Cost: not reported by any provider."
	}
	return text
}

func has(m map[string]interface{}, key string) bool {
	_, ok := m[key].(float64)
	return ok
}
