package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

// MeterWindow is a live provider-owned quota reading. It is intentionally not
// connected to attributed envelope tokens: no token-to-percent conversion has
// been measured for any pool.
type MeterWindow struct {
	Label       string
	UsedPercent float64
	ResetsAt    string
}

type Meter map[string][]MeterWindow

// CommandRunner makes the CodexBar seam injectable. Tests provide bytes or an
// error instead of executing the live command.
type CommandRunner func(context.Context, string, ...string) ([]byte, error)

func ExecCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

func CodexBar(ctx context.Context) (Meter, error) {
	return ReadCodexBar(ctx, ExecCommand)
}

func ReadCodexBar(ctx context.Context, runner CommandRunner) (Meter, error) {
	data, err := runner(ctx, "codexbar", "usage", "--json")
	if err != nil {
		return nil, fmt.Errorf("ledger: codexbar usage: %w", err)
	}
	return DecodeMeter(data)
}

// DecodeMeter accepts CodexBar's provider/window JSON without making a live
// meter an API dependency. The shape has changed between CodexBar releases,
// so this decoder finds provider-tagged window objects instead of binding the
// historical ledger to one release's private structs.
func DecodeMeter(data []byte) (Meter, error) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, fmt.Errorf("ledger: codexbar returned no JSON")
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("ledger: decode codexbar JSON: %w", err)
	}
	meter := make(Meter)
	collectMeter(raw, "", "", meter)
	if len(meter) == 0 {
		return nil, fmt.Errorf("ledger: codexbar JSON had no provider windows")
	}
	for provider, windows := range meter {
		meter[provider] = uniqueWindows(windows)
	}
	return meter, nil
}

func uniqueWindows(windows []MeterWindow) []MeterWindow {
	seen := make(map[string]struct{}, len(windows))
	result := make([]MeterWindow, 0, len(windows))
	for _, window := range windows {
		key := window.Label + "\x00" + strconv.FormatFloat(window.UsedPercent, 'f', -1, 64) + "\x00" + window.ResetsAt
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, window)
	}
	sort.SliceStable(result, func(i, j int) bool {
		return windowRank(result[i].Label) < windowRank(result[j].Label)
	})
	return result
}

func windowRank(label string) int {
	switch strings.ToLower(label) {
	case "5h", "5-hour", "five-hour":
		return 0
	case "daily", "24h":
		return 1
	case "weekly", "7d":
		return 2
	default:
		return 3
	}
}

func collectMeter(value any, provider, label string, meter Meter) {
	switch current := value.(type) {
	case []any:
		for _, item := range current {
			collectMeter(item, provider, label, meter)
		}
	case map[string]any:
		if found := stringField(current, "provider", "provider_name", "service"); found != "" {
			provider = found
		}
		if title := stringField(current, "title"); title != "" {
			label = title
		} else if id := stringField(current, "id"); id != "" && strings.Contains(id, "scoped") {
			label = id
		}
		if provider != "" {
			if percent, ok := numberField(current, "usedPercent", "used_percent", "percent_used"); ok {
				if label == "" {
					label = windowLabel(current)
				}
				window := MeterWindow{
					Label:       label,
					UsedPercent: percent,
					ResetsAt:    stringField(current, "resetsAt", "resets_at", "resetAt", "reset_at"),
				}
				meter[provider] = append(meter[provider], window)
				return
			}
		}
		for key, child := range current {
			childLabel := label
			if key != "window" {
				childLabel = ""
			}
			collectMeter(child, provider, childLabel, meter)
		}
	}
}

func stringField(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := object[key].(string); ok {
			return value
		}
	}
	return ""
}

func numberField(object map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		switch value := object[key].(type) {
		case float64:
			return value, true
		case json.Number:
			parsed, err := value.Float64()
			if err == nil {
				return parsed, true
			}
		case string:
			parsed, err := strconv.ParseFloat(strings.TrimSuffix(value, "%"), 64)
			if err == nil {
				return parsed, true
			}
		}
	}
	return 0, false
}

func windowLabel(object map[string]any) string {
	if label := stringField(object, "label", "window", "window_name", "kind", "name"); label != "" {
		return label
	}
	if minutes, ok := numberField(object, "windowMinutes", "window_minutes", "durationMinutes", "duration_minutes"); ok {
		switch int(minutes) {
		case 300:
			return "5h"
		case 1440:
			return "daily"
		case 10080:
			return "weekly"
		default:
			return fmt.Sprintf("%dm", int(minutes))
		}
	}
	return "window"
}
