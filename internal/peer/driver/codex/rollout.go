package codex

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ResolveObservedModel is the Go port of lib/codex-model-resolve.sh's
// resolve_codex_model: given a codex thread id, find its rollout file under
// <codexHome>/sessions and return the model recorded in its turn_context
// payload, or "" if the rollout (or its turn_context) cannot be found.
//
// IDENTITY: a requested model is not evidence of what ran. This is the
// one place that evidence comes from.
func ResolveObservedModel(codexHome, threadID string) string {
	if threadID == "" {
		return ""
	}
	sessionsDir := filepath.Join(codexHome, "sessions")
	entries, err := findRollouts(sessionsDir, threadID)
	if err != nil || len(entries) == 0 {
		return ""
	}
	// Newest rollout wins: thread ids are unique, but be deterministic
	// anyway, matching the shell implementation's `sort | tail -1`.
	sort.Strings(entries)
	rollout := entries[len(entries)-1]
	return modelFromRollout(rollout)
}

func findRollouts(dir, threadID string) ([]string, error) {
	var matches []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			return nil
		}
		name := filepath.Base(path)
		if strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, threadID+".jsonl") {
			matches = append(matches, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return matches, nil
}

type rolloutUsageSnapshot struct {
	InputTokens           int64
	CachedInputTokens     int64
	OutputTokens          int64
	ReasoningOutputTokens int64
	UsedPercent           *float64
	WindowMinutes         *int64
	ResetsAt              *int64
}

func latestUsageForThread(codexHome, threadID string) (rolloutUsageSnapshot, bool) {
	if threadID == "" {
		return rolloutUsageSnapshot{}, false
	}
	entries, err := findRollouts(filepath.Join(codexHome, "sessions"), threadID)
	if err != nil || len(entries) == 0 {
		return rolloutUsageSnapshot{}, false
	}
	sort.Strings(entries)
	return latestRolloutTokenUsage(entries[len(entries)-1])
}

func latestRolloutTokenUsage(path string) (rolloutUsageSnapshot, bool) {
	f, err := os.Open(path)
	if err != nil {
		return rolloutUsageSnapshot{}, false
	}
	defer f.Close()

	var latest rolloutUsageSnapshot
	found := false
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var obj struct {
			Type    string `json:"type"`
			Payload struct {
				Type string `json:"type"`
				Info struct {
					TotalTokenUsage struct {
						InputTokens           *int64 `json:"input_tokens"`
						CachedInputTokens     *int64 `json:"cached_input_tokens"`
						OutputTokens          *int64 `json:"output_tokens"`
						ReasoningOutputTokens *int64 `json:"reasoning_output_tokens"`
					} `json:"total_token_usage"`
				} `json:"info"`
				RateLimits struct {
					Primary *struct {
						UsedPercent   *float64 `json:"used_percent"`
						WindowMinutes *int64   `json:"window_minutes"`
						ResetsAt      *int64   `json:"resets_at"`
					} `json:"primary"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		if obj.Type != "event_msg" || obj.Payload.Type != "token_count" {
			continue
		}
		u := obj.Payload.Info.TotalTokenUsage
		if u.InputTokens == nil || u.OutputTokens == nil {
			continue
		}
		snap := rolloutUsageSnapshot{InputTokens: *u.InputTokens, OutputTokens: *u.OutputTokens}
		if u.CachedInputTokens != nil {
			snap.CachedInputTokens = *u.CachedInputTokens
		}
		if u.ReasoningOutputTokens != nil {
			snap.ReasoningOutputTokens = *u.ReasoningOutputTokens
		}
		if obj.Payload.RateLimits.Primary != nil {
			snap.UsedPercent = obj.Payload.RateLimits.Primary.UsedPercent
			snap.WindowMinutes = obj.Payload.RateLimits.Primary.WindowMinutes
			snap.ResetsAt = obj.Payload.RateLimits.Primary.ResetsAt
		}
		latest = snap
		found = true
	}
	return latest, found
}

func modelFromRollout(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	var model string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var obj struct {
			Type    string `json:"type"`
			Payload struct {
				Model string `json:"model"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}
		if obj.Type == "turn_context" && obj.Payload.Model != "" {
			model = obj.Payload.Model
		}
	}
	return model
}
