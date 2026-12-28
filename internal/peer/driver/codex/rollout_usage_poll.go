// rollout_usage_poll.go implements the owner-reviewed fix for a hire voice
// being one `codex exec` call, whose --json stream reports turn.completed
// usage exactly once, at exit — so telemetry.go's mapTurnCompleted never
// fires mid-run at all. The only
// mid-run source is codex's own session rollout file
// (<CodexHome>/sessions/.../rollout-<threadID>.jsonl), which logs a
// token_count event_msg line, carrying a CUMULATIVE total_token_usage
// plus rate_limits.primary quota, roughly once per model request. This
// polls that file at a bounded interval and emits turn_usage_observed
// the same way mapTurnCompleted does, labelled source "rollout" — the
// seat's own session-log testimony, the same disclosure model_observed
// already carries.
package codex

import (
	"context"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

// DefaultRolloutUsagePollInterval is the documented default; 30s matches
// the owner-approved review's own figure.
const DefaultRolloutUsagePollInterval = 30 * time.Second

// ResolveRolloutUsagePollInterval reads PEER_CODEX_USAGE_POLL_INTERVAL,
// mirroring provstream.ResolveStallTimeout's pattern: "0" disables
// polling, an empty or unparseable value falls back to the default.
func ResolveRolloutUsagePollInterval(getenv func(string) string) time.Duration {
	if getenv == nil {
		return DefaultRolloutUsagePollInterval
	}
	raw := getenv("PEER_CODEX_USAGE_POLL_INTERVAL")
	if raw == "" {
		return DefaultRolloutUsagePollInterval
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return DefaultRolloutUsagePollInterval
	}
	return d
}

func subtractUsage(latest, baseline rolloutUsageSnapshot) rolloutUsageSnapshot {
	sub := func(a, b int64) int64 {
		if a < b {
			return 0
		}
		return a - b
	}
	return rolloutUsageSnapshot{
		InputTokens:           sub(latest.InputTokens, baseline.InputTokens),
		CachedInputTokens:     sub(latest.CachedInputTokens, baseline.CachedInputTokens),
		OutputTokens:          sub(latest.OutputTokens, baseline.OutputTokens),
		ReasoningOutputTokens: sub(latest.ReasoningOutputTokens, baseline.ReasoningOutputTokens),
		UsedPercent:           latest.UsedPercent,
		WindowMinutes:         latest.WindowMinutes,
		ResetsAt:              latest.ResetsAt,
	}
}

func rolloutQuotaData(s rolloutUsageSnapshot) map[string]interface{} {
	if s.UsedPercent == nil && s.WindowMinutes == nil && s.ResetsAt == nil {
		return nil
	}
	q := map[string]interface{}{}
	if s.UsedPercent != nil {
		q["used_percent"] = *s.UsedPercent
	}
	if s.WindowMinutes != nil {
		q["window_minutes"] = *s.WindowMinutes
	}
	if s.ResetsAt != nil {
		q["resets_at"] = *s.ResetsAt
	}
	return q
}

func startRolloutUsagePoll(ctx context.Context, emitter provstream.Emitter, codexHome, engagementID string, turn int, resumedThreadID string, interval time.Duration, threadIDFn func() string) func() {
	if emitter == nil || interval <= 0 {
		return func() {}
	}
	baseline, haveBaseline := rolloutUsageSnapshot{}, false
	knownThreadID := resumedThreadID
	if knownThreadID != "" {
		baseline, _ = latestUsageForThread(codexHome, knownThreadID)
		haveBaseline = true
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-ticker.C:
			}
			if knownThreadID == "" {
				knownThreadID = threadIDFn()
				if knownThreadID == "" {
					continue
				}
			}
			latest, ok := latestUsageForThread(codexHome, knownThreadID)
			if !ok {
				continue
			}
			if !haveBaseline {
				baseline, haveBaseline = rolloutUsageSnapshot{}, true
			}
			delta := subtractUsage(latest, baseline)
			metrics := turnUsageMetrics(&delta.InputTokens, &delta.OutputTokens, &delta.ReasoningOutputTokens, &delta.CachedInputTokens)
			if metrics == nil {
				continue
			}
			data := map[string]interface{}{"turn": turn, "source": "rollout"}
			if q := rolloutQuotaData(latest); q != nil {
				data["quota"] = q
			}
			_ = emitter.Emit(engagementID, pevent.TurnUsageObserved, data, metrics)
		}
	}()
	return func() {
		close(stopCh)
		<-doneCh
	}
}
