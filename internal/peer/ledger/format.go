package ledger

import (
	"fmt"
	"math"
	"strings"
	"text/tabwriter"
)

// FormatSeats renders separate pool rows only. In particular it deliberately
// has no aggregate row: pools have independent provider quotas and no exchange
// rate between their attributed consumption.
func FormatSeats(summaries []Summary, meter Meter) string {
	var out strings.Builder
	tw := tabwriter.NewWriter(&out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "agent\tengagements\tmeasured\tai_credits\tpremium_req\tin+out(k)\tcache_r(k)\tcache_w(k)\tthinking(k)\tweighted(k)\tbu\tpool fill\tresets\tflags")
	for _, summary := range summaries {
		fill, resets := meterFields(summary.Pool, meter)
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			summary.Pool,
			summary.Engagements,
			formatCoverage(summary),
			formatAICredits(summary),
			formatPremiumRequestCost(summary),
			formatQuantity(summary.InputOutput),
			formatQuantity(summary.CacheRead),
			formatQuantity(summary.CacheWrite),
			formatQuantity(summary.Thinking),
			formatDecimal(summary.Weighted),
			formatBurnUnits(summary),
			fill,
			resets,
			strings.Join(summary.Flags, "; "),
		)
	}
	fmt.Fprintln(tw, "orchestrator  counted in the 5h row above")
	tw.Flush()
	return out.String()
}

// FormatBead is intentionally a screening report: registry BeadID tells us
// which captured turns belong to the bead, but says nothing about later rework.
func FormatBead(beadID string, summaries []Summary) string {
	var out strings.Builder
	fmt.Fprintf(&out, "peer ledger bead %s\n", beadID)
	tw := tabwriter.NewWriter(&out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "seat\tturns\tmeasured\tai_credits\tpremium_req\tin+out(k)\tcache_r(k)\tcache_w(k)\tthinking(k)\tweighted(k)\tbu\tflags")
	for _, summary := range summaries {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			summary.Pool,
			summary.Turns,
			formatCoverage(summary),
			formatAICredits(summary),
			formatPremiumRequestCost(summary),
			formatQuantity(summary.InputOutput),
			formatQuantity(summary.CacheRead),
			formatQuantity(summary.CacheWrite),
			formatQuantity(summary.Thinking),
			formatDecimal(summary.Weighted),
			formatBurnUnits(summary),
			strings.Join(summary.Flags, "; "),
		)
	}
	tw.Flush()
	fmt.Fprintln(&out, "grouped by the bead id recorded on each turn; rework is not counted")
	return out.String()
}

func meterFields(pool string, meter Meter) (string, string) {
	if meter == nil {
		return "unknown", "unknown"
	}
	windows := meter[pool]
	if len(windows) == 0 {
		return "unknown", "unknown"
	}
	fills := make([]string, 0, len(windows))
	resets := make([]string, 0, len(windows))
	for _, window := range windows {
		fills = append(fills, fmt.Sprintf("%s %s", window.Label, formatPercent(window.UsedPercent)))
		if window.ResetsAt == "" {
			resets = append(resets, window.Label+": unknown")
		} else {
			resets = append(resets, window.Label+": "+window.ResetsAt)
		}
	}
	return strings.Join(fills, " / "), strings.Join(resets, " / ")
}

// formatCoverage is the denominator every other cell in the row is read
// against. "43/48" says the arithmetic beside it covers 43 turns; a cell may
// still carry its own, smaller coverage, which its ≥ marks.
func formatCoverage(summary Summary) string {
	return fmt.Sprintf("%d/%d", summary.MeasuredTurns, summary.Turns)
}

func formatQuantity(quantity Quantity) string {
	if quantity.Empty() {
		return "unknown"
	}
	return floorPrefix(quantity.Floor()) + fmt.Sprintf("%.1f", float64(quantity.Value)/1000)
}

func formatAICredits(summary Summary) string {
	if summary.Pool != "copilot" {
		return "n/a"
	}
	if summary.AICreditsNano.Empty() {
		return "unknown"
	}
	credits, nano := summary.AICreditsNano.Value/1_000_000_000, summary.AICreditsNano.Value%1_000_000_000
	return floorPrefix(summary.AICreditsNano.Floor()) + fmt.Sprintf("%d.%09d", credits, nano)
}

func formatPremiumRequestCost(summary Summary) string {
	if summary.Pool != "copilot" {
		return "n/a"
	}
	if summary.PremiumRequestCost.Empty() {
		return "unknown"
	}
	return floorPrefix(summary.PremiumRequestCost.Floor()) + fmt.Sprintf("%.3f", summary.PremiumRequestCost.Value)
}

func formatDecimal(quantity DecimalQuantity) string {
	if quantity.Empty() {
		return "unknown"
	}
	return floorPrefix(quantity.Floor()) + fmt.Sprintf("%.1f", quantity.Value/1000)
}

func formatBurnUnits(summary Summary) string {
	if summary.BurnUnitsNA {
		return "n/a"
	}
	if summary.BurnUnits.Empty() {
		return "unknown"
	}
	return floorPrefix(summary.BurnUnits.Floor()) + fmt.Sprintf("%.3f", summary.BurnUnits.Value/1_000_000)
}

func floorPrefix(floor bool) string {
	if floor {
		return "≥"
	}
	return ""
}

func formatPercent(value float64) string {
	if math.Mod(value, 1) == 0 {
		return fmt.Sprintf("%.0f%%", value)
	}
	return fmt.Sprintf("%.1f%%", value)
}
