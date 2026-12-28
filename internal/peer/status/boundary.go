package status

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/toolsummary"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

// Unadmitted is what a field outside the allowlist renders as. It is a
// constant, never derived from the rejected value: the rejected bytes do
// not cross in any form, not even truncated or escaped.
const Unadmitted = "(unadmitted)"

var admittedEventTypes = map[string]bool{
	string(pevent.EngagementStarted):        true,
	string(pevent.EngagementCaptured):       true,
	string(pevent.EngagementFailed):         true,
	string(pevent.WorkflowLaunchEnriched):   true,
	string(pevent.WorkflowTerminated):       true,
	string(pevent.TelemetrySilent):          true,
	string(pevent.StallWarning):             true, // retired but still present in archived logs
	string(pevent.LeaseRenewed):             true,
	string(pevent.LeaseStateChanged):        true,
	string(pevent.ToolUsePre):               true,
	string(pevent.ToolUsePost):              true,
	string(pevent.AgentResponse):            true, // retained deprecated-but-valid; still present in archived logs
	string(pevent.AgentMessageObserved):     true,
	string(pevent.EngagementParentFinished): true, // parent-only terminal receipt
	string(pevent.TurnUsageObserved):        true,
	"engagement_nudged":                     true,
	"engagement_retired":                    true,
	"panel_start":                           true,
	"panel_complete":                        true,
}

func admitEventType(raw string) (string, bool) {
	if admittedEventTypes[raw] {
		return raw, true
	}
	return Unadmitted, false
}

func admitTimestamp(raw string) (string, bool) {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return Unadmitted, false
	}
	return t.UTC().Format(time.RFC3339Nano), true
}

func admit(eventType, timestamp string) (admittedEvent, int) {
	var out admittedEvent
	rejected := 0
	if eventType != "" {
		v, ok := admitEventType(eventType)
		out.eventType = v
		if !ok {
			rejected++
		}
	}
	if timestamp != "" {
		v, ok := admitTimestamp(timestamp)
		out.timestamp = v
		if !ok {
			rejected++
		}
	}
	return out, rejected
}

type admittedEvent struct {
	eventType string
	timestamp string
}

func admitToolName(raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	clean := raw
	truncated := false
	if len(clean) > maxToolNameBytes {
		clean = clean[:maxToolNameBytes]
		truncated = true
	}
	out := make([]byte, 0, len(clean))
	substituted := false
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			out = append(out, c)
		default:
			out = append(out, '_')
			substituted = true
		}
	}
	if truncated || substituted {
		return Unadmitted, false
	}
	return string(out), true
}

const maxToolNameBytes = 64

var admittedObservations = map[string]bool{
	"no_decoded_event_no_raw_output":      true,
	"no_decoded_event_raw_output_present": true,
}

func admitObservation(raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	if admittedObservations[raw] {
		return raw, true
	}
	return Unadmitted, false
}

// Outcomes describe a witnessed numeric process exit, never provider prose or
// absence of an error. Unknown numeric conventions stay unobserved.
const OutcomeUnobserved = "unobserved"

func admitOutcome(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return OutcomeUnobserved, true
	}
	var code int
	if json.Unmarshal(raw, &code) != nil || code < 0 || code > 255 {
		return OutcomeUnobserved, false
	}
	if code == 0 {
		return "exit_zero", true
	}
	return "exit_nonzero", true
}

func admitCommand(raw json.RawMessage) (string, *int, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil, true
	}
	var summary struct {
		Binary string `json:"binary"`
		Argc   *int   `json:"argc"`
	}
	if json.Unmarshal(raw, &summary) != nil {
		return "other", nil, false
	}
	if summary.Binary == "" {
		return "other", nil, false
	}
	return toolsummary.Admit(summary.Binary, summary.Argc)
}

type usageMetrics struct {
	TokensIn         *int64
	TokensOut        *int64
	ThinkingTokens   *int64
	CacheReadTokens  *int64
	CacheWriteTokens *int64
	NanoAIU          *int64
	PremiumRequests  *int64
}

func admitUsageMetrics(raw json.RawMessage) (usageMetrics, int) {
	if len(raw) == 0 || string(raw) == "null" {
		return usageMetrics{}, 0
	}
	var wire struct {
		TokensIn         *int64 `json:"tokens_in"`
		TokensOut        *int64 `json:"tokens_out"`
		ThinkingTokens   *int64 `json:"thinking_tokens"`
		CacheReadTokens  *int64 `json:"cache_read_tokens"`
		CacheWriteTokens *int64 `json:"cache_write_tokens"`
		NanoAIU          *int64 `json:"nano_aiu"`
		PremiumRequests  *int64 `json:"premium_requests"`
	}
	if json.Unmarshal(raw, &wire) != nil {
		return usageMetrics{}, 1
	}
	var out usageMetrics
	rejected := 0
	for _, f := range []struct {
		in  *int64
		out **int64
	}{
		{wire.TokensIn, &out.TokensIn},
		{wire.TokensOut, &out.TokensOut},
		{wire.ThinkingTokens, &out.ThinkingTokens},
		{wire.CacheReadTokens, &out.CacheReadTokens},
		{wire.CacheWriteTokens, &out.CacheWriteTokens},
		{wire.NanoAIU, &out.NanoAIU},
		{wire.PremiumRequests, &out.PremiumRequests},
	} {
		if f.in == nil {
			continue
		}
		if *f.in < 0 {
			rejected++
			continue
		}
		*f.out = f.in
	}
	return out, rejected
}

type usageEventData struct {
	Turn   json.RawMessage `json:"turn"`
	Source string          `json:"source"`
	Quota  json.RawMessage `json:"quota"`
}

func admitUsageTurn(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var n int
	if json.Unmarshal(raw, &n) != nil || n < 1 {
		return 0, false
	}
	return n, true
}

func admitUsageSource(raw string) (string, bool) {
	switch raw {
	case "":
		return "turn_completed", true
	case "rollout", "stream", "turn_completed", "checkpoint":
		return raw, true
	default:
		return "turn_completed", false
	}
}

func admitUsageQuota(raw json.RawMessage) (UsageQuota, int) {
	if len(raw) == 0 || string(raw) == "null" {
		return UsageQuota{}, 0
	}
	var wire struct {
		UsedPercent   *float64 `json:"used_percent"`
		WindowMinutes *int64   `json:"window_minutes"`
		ResetsAt      *int64   `json:"resets_at"`
	}
	if json.Unmarshal(raw, &wire) != nil {
		return UsageQuota{}, 1
	}
	var out UsageQuota
	rejected := 0
	if wire.UsedPercent != nil {
		if *wire.UsedPercent < 0 {
			rejected++
		} else {
			out.UsedPercent = wire.UsedPercent
		}
	}
	if wire.WindowMinutes != nil {
		if *wire.WindowMinutes < 0 {
			rejected++
		} else {
			out.WindowMinutes = wire.WindowMinutes
		}
	}
	if wire.ResetsAt != nil {
		if *wire.ResetsAt < 0 {
			rejected++
		} else {
			out.ResetsAt = wire.ResetsAt
		}
	}
	return out, rejected
}

// OtherToolFact is the fixed placeholder for a call that is neither a
// closed-vocabulary command (admitCommand) nor a path proven inside the
// engagement's worktree (admitTargetPath). A tool's own
// reported name is never the fallback: it was never matched against a
// closed set or resolved against the filesystem.
const OtherToolFact = "other tool"

func toolActivityFact(commandBinary string, argumentCount *int, targetPath string) string {
	switch {
	case commandBinary != "" && commandBinary != "other":
		if argumentCount == nil {
			return commandBinary
		}
		return commandBinary + " argc=" + strconv.Itoa(*argumentCount)
	case targetPath != "":
		return targetPath
	default:
		return OtherToolFact
	}
}

func admitTargetPath(raw string, root *string) (string, bool) {
	if raw == "" || root == nil || *root == "" {
		return "", false
	}
	base, err := filepath.EvalSymlinks(*root)
	if err != nil {
		return "", false
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return "", false
	}
	candidate := raw
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(base, candidate)
	}
	candidate = filepath.Clean(candidate)
	dir, err := filepath.EvalSymlinks(filepath.Dir(candidate))
	if err != nil {
		return "", false
	}
	resolved := filepath.Join(dir, filepath.Base(candidate))
	rel, err := filepath.Rel(base, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}
