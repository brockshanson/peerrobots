package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestAggregateNormalizesEachSeatAndRespectsGeminiCacheGate(t *testing.T) {
	book := defaultBook(t)
	codex := fixtureEnvelope(t, "codex-envelope.json")
	gemini := fixtureEnvelope(t, "gemini-envelope.json")
	claude := fixtureEnvelope(t, "claude-consult-envelope.json")

	summaries, err := Aggregate([]envelope.Envelope{codex, gemini, claude}, book)
	if err != nil {
		t.Fatal(err)
	}

	gotCodex := summaryFor(t, summaries, "codex")
	if gotCodex.InputOutput.Value != 137890 || !gotCodex.InputOutput.Known() {
		t.Fatalf("codex normalized in+out = %#v, want 137890 known", gotCodex.InputOutput)
	}
	if !closeEnough(gotCodex.Weighted.Value, 212565.2) {
		t.Fatalf("codex weighted = %v, want 212565.2", gotCodex.Weighted.Value)
	}
	if !closeEnough(gotCodex.BurnUnits.Value, 531413) {
		t.Fatalf("codex bu tokens = %v, want 531413", gotCodex.BurnUnits.Value)
	}
	if gotCodex.Thinking.Value != 9373 {
		t.Fatalf("codex thinking = %#v, must remain displayed but unsummed", gotCodex.Thinking)
	}

	gotClaude := summaryFor(t, summaries, "claude")
	if gotClaude.InputOutput.Value != 9770 || !gotClaude.InputOutput.Known() {
		t.Fatalf("claude disjoint in+out = %#v, want 9770 known", gotClaude.InputOutput)
	}
	if !closeEnough(gotClaude.Weighted.Value, 75138.4) {
		t.Fatalf("claude weighted = %v, want 75138.4", gotClaude.Weighted.Value)
	}
	if !gotClaude.BurnUnitsNA {
		t.Fatal("claude burn units must remain n/a without a published pool ratio")
	}

	gotGemini := summaryFor(t, summaries, "gemini")
	if gotGemini.InputOutput.Value != 49435 || !gotGemini.InputOutput.Known() {
		t.Fatalf("gemini in+out = %#v, want 49435 known", gotGemini.InputOutput)
	}
	if !closeEnough(gotGemini.Weighted.Value, 49435) {
		t.Fatalf("gemini weighted = %v, want no cache weight", gotGemini.Weighted.Value)
	}
	if !gotGemini.CacheRead.Known() || gotGemini.CacheRead.Value != 159092 {
		t.Fatalf("gemini cache read = %#v, want its reported value displayed", gotGemini.CacheRead)
	}
	if !contains(gotGemini.Flags, "cache_read: unmeasured relation") {
		t.Fatalf("gemini flags = %q, want cache gate", gotGemini.Flags)
	}
}

func TestAggregateCopilotKeepsCreditsPremiumCostAndTokensSeparate(t *testing.T) {
	input, cacheRead, cacheWrite, output, thinking := int64(2794), int64(5120), int64(0), int64(45), int64(0)
	premium := 1.0
	copilot := envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: "eng_copilot_usage", Turn: 1, Seat: "copilot", DriverTier: "process",
		Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("auto"),
		Usage: envelope.Usage{Availability: envelope.UsageReported, Input: &input, CacheRead: &cacheRead, CacheWrite: &cacheWrite, Output: &output, Thinking: &thinking,
			Billing:        envelope.Billing{Mode: envelope.BillingCredits, Evidence: envelope.EvidenceUsageReport, Observed: "fixture"},
			ProviderBilled: &envelope.ProviderBilled{Unit: envelope.BilledUnitAICredit, NanoAmount: 35310000, Status: envelope.BilledStatusComplete, PremiumRequestCost: &premium}},
		StartedAt: "2026-12-06T00:00:00Z", EndedAt: "2026-12-06T00:00:01Z",
	}
	summaries, err := Aggregate([]envelope.Envelope{copilot}, defaultBook(t))
	if err != nil {
		t.Fatal(err)
	}
	got := summaryFor(t, summaries, "copilot")
	if !got.BurnUnitsNA || got.AICreditsNano.Value != 35310000 || !got.AICreditsNano.Known() || got.PremiumRequestCost.Value != 1 || !got.PremiumRequestCost.Known() {
		t.Fatalf("copilot billing summary = %+v", got)
	}
	if got.InputOutput.Value != 2839 || got.CacheRead.Value != 5120 || got.Weighted.Measured != 0 {
		t.Fatalf("copilot token diagnostics were priced or lost: %+v", got)
	}
	human := FormatSeats(summaries, nil)
	if !strings.Contains(human, "ai_credits") || !strings.Contains(human, "0.035310000") || !strings.Contains(human, "1.000") || !strings.Contains(human, "n/a") {
		t.Fatalf("copilot human ledger output =\n%s", human)
	}
	wire, err := json.Marshal(got)
	if err != nil || !bytes.Contains(wire, []byte(`"ai_credits_nano":{"value":35310000`)) || !bytes.Contains(wire, []byte(`"premium_request_cost":{"value":1`)) {
		t.Fatalf("copilot ledger JSON = %s err=%v", wire, err)
	}
}

func TestACopilotTurnWithoutCacheOrThinkingCountsLeavesTheTotalsIncomplete(t *testing.T) {
	turn := func(n int, value *int64) envelope.Envelope {
		return envelope.Envelope{
			EnvelopeVersion: envelope.Version, EngagementID: "eng_copilot_partial", Turn: n, Seat: "copilot", DriverTier: "process",
			Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("auto"),
			Usage: envelope.Usage{Availability: envelope.UsageReported, Input: int64ptr(10), Output: int64ptr(5), CacheRead: value, CacheWrite: value, Thinking: value},
		}
	}
	summaries, err := Aggregate([]envelope.Envelope{turn(1, int64ptr(7)), turn(2, nil)}, defaultBook(t))
	if err != nil {
		t.Fatal(err)
	}
	got := summaryFor(t, summaries, "copilot")
	for name, total := range map[string]Quantity{"cache read": got.CacheRead, "cache write": got.CacheWrite, "thinking": got.Thinking} {
		if total.Value != 7 || total.Known() {
			t.Errorf("%s = %+v, want 7 and incomplete", name, total)
		}
	}
	if !got.InputOutput.Known() || got.InputOutput.Value != 30 {
		t.Errorf("input and output = %+v, want a complete 30", got.InputOutput)
	}
}

func int64ptr(v int64) *int64 { return &v }

func TestAggregateExcludesHistoricalHarnessEnvelopesFromTheClaudePool(t *testing.T) {
	book := defaultBook(t)
	historicalHarness := envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    "eng_historical_harness_0000000001",
		Turn:            1,
		Seat:            "claude",
		DriverTier:      "session",
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.Continuation{Kind: "session", Scope: envelope.ScopeAnySession},
		Model:           envelope.UnverifiedModel("unknown"),
		Usage: envelope.Usage{
			Availability: envelope.UsageReported,
			Input:        int64ptr(1000),
			Output:       int64ptr(2000),
		},
		StartedAt: "2026-08-01T00:00:00Z",
		EndedAt:   "2026-08-01T00:00:05Z",
	}

	summaries, err := Aggregate([]envelope.Envelope{historicalHarness}, book)
	if err != nil {
		t.Fatal(err)
	}
	gotClaude := summaryFor(t, summaries, "claude")
	if gotClaude.Turns != 0 || gotClaude.Engagements != 0 {
		t.Fatalf("a historical harness envelope (seat=claude, driver_tier=session) folded into the claude ask "+
			"pool: %+v — isHistoricalHarnessEnvelope must exclude it before the pool lookup", gotClaude)
	}

	genuineAskClaude := historicalHarness
	genuineAskClaude.EngagementID = "eng_genuine_ask_claude_00000001"
	genuineAskClaude.DriverTier = "process"
	genuineAskClaude.Continuation = envelope.NoneContinuation()
	summaries2, err := Aggregate([]envelope.Envelope{genuineAskClaude}, book)
	if err != nil {
		t.Fatal(err)
	}
	got2 := summaryFor(t, summaries2, "claude")
	if got2.Turns != 1 || got2.Engagements != 1 {
		t.Fatalf("a genuine tier-1 ask-claude envelope (driver_tier=process) was wrongly excluded: %+v", got2)
	}
}

func TestAggregateIgnoresNewHarnessSeatEntirely(t *testing.T) {
	book := defaultBook(t)
	newHarness := envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    "eng_new_harness_000000000000001",
		Turn:            1,
		Seat:            "harness",
		DriverTier:      "session",
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.Continuation{Kind: "session", Scope: envelope.ScopeAnySession},
		Model:           envelope.UnverifiedModel("unknown"),
		Usage:           envelope.Usage{Availability: envelope.UsageReported, Input: int64ptr(10), Output: int64ptr(20)},
		StartedAt:       "2026-09-28T00:00:00Z",
		EndedAt:         "2026-09-28T00:00:05Z",
	}
	summaries, err := Aggregate([]envelope.Envelope{newHarness}, book)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range summaries {
		if s.Turns != 0 || s.Engagements != 0 {
			t.Fatalf("seat %q accumulated a harness envelope it should not track: %+v", s.Pool, s)
		}
	}
}

func TestAggregateResolvesAliasAndUsesConservativeFallback(t *testing.T) {
	book := defaultBook(t)
	gemini := fixtureEnvelope(t, "gemini-envelope.json")
	codex := fixtureEnvelope(t, "codex-envelope.json")
	unknown := codex
	observed := "gpt-5.6-unknown"
	unknown.Model.Observed = &observed

	summaries, err := Aggregate([]envelope.Envelope{gemini, unknown}, book)
	if err != nil {
		t.Fatal(err)
	}
	if flags := summaryFor(t, summaries, "gemini").Flags; containsPrefix(flags, "model ") {
		t.Fatalf("Gemini display alias did not resolve: %q", flags)
	}
	got := summaryFor(t, summaries, "codex")
	if !closeEnough(got.BurnUnits.Value, 1752276) {
		t.Fatalf("unknown model bu = %v, want the most expensive model as fallback", got.BurnUnits.Value)
	}
	if !containsPrefix(got.Flags, "model gpt-5.6-unknown missing pricebook: fallback gpt-6.2-sol") {
		t.Fatalf("unknown-model flags = %q", got.Flags)
	}

	unverified := codex
	unverified.Model.Verification = envelope.Unverified
	summaries, err = Aggregate([]envelope.Envelope{unverified}, book)
	if err != nil {
		t.Fatal(err)
	}
	if !closeEnough(summaryFor(t, summaries, "codex").BurnUnits.Value, 1752276) {
		t.Fatal("unverified model must use the most-expensive pool multiplier")
	}
}

func TestLoadPricebookUsesRootOverride(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pricebook.json"), []byte(`{"codex":{"custom":{"multiplier":9,"cache_read_weight":0,"cache_write_weight":0,"input_includes_cache":true,"output_includes_thinking":true,"aliases":[]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	book, err := LoadPricebook(root)
	if err != nil {
		t.Fatal(err)
	}
	price, key, fallback, err := book.priceFor("codex", "custom", false)
	if err != nil || key != "custom" || fallback || price.Multiplier == nil || *price.Multiplier != 9 {
		t.Fatalf("override lookup = price=%#v key=%q fallback=%v err=%v", price, key, fallback, err)
	}
}

func TestBeadGroupsOnlyExistingRegistryBeadID(t *testing.T) {
	root := t.TempDir()
	env := fixtureEnvelope(t, "codex-envelope.json")
	envelopeDir := filepath.Join(root, "envelopes", env.EngagementID)
	if err := os.MkdirAll(envelopeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(envelopeDir, "1.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	registryDir := filepath.Join(root, "registry")
	if err := os.MkdirAll(registryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	row := []byte(`{"engagement_id":"eng_01kzch64yrkgwytrtyw2k34kgk","bead_id":"PeerRobots-example"}`)
	if err := os.WriteFile(filepath.Join(registryDir, env.EngagementID+".json"), row, 0o644); err != nil {
		t.Fatal(err)
	}

	summaries, err := Bead(QueryOptions{Root: root}, "PeerRobots-example")
	if err != nil {
		t.Fatal(err)
	}
	if got := summaryFor(t, summaries, "codex"); got.Turns != 1 || got.Engagements != 1 {
		t.Fatalf("bead grouping = %+v, want one captured codex turn", got)
	}
	if got := summaryFor(t, summaries, "gemini"); got.Turns != 0 || got.Engagements != 0 {
		t.Fatalf("unrelated pool must stay empty: %+v", got)
	}
}

func TestReadCodexBarInjectsCommandAndErrorsSoftly(t *testing.T) {
	meter, err := ReadCodexBar(context.Background(), func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "codexbar" || strings.Join(args, " ") != "usage --json" {
			t.Fatalf("command = %s %s", name, strings.Join(args, " "))
		}
		return []byte(`[
  {"provider":"codex","usage":{"secondary":{"usedPercent":11,"resetsAt":"2026-08-16T04:29:00Z","windowMinutes":10080}}},
  {"provider":"claude","usage":{"primary":{"usedPercent":17,"resetsAt":"10:40pm","windowMinutes":300},"secondary":{"usedPercent":46,"resetsAt":"Aug 16","windowMinutes":10080},"extraRateWindows":[{"title":"Fable only","window":{"usedPercent":18,"windowMinutes":10080}}]}},
  {"provider":"gemini","usage":{"primary":{"usedPercent":0,"resetsAt":"in 23h","windowMinutes":1440},"secondary":{"usedPercent":0,"resetsAt":"in 23h","windowMinutes":1440}}}
]`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(meter["claude"]) != 3 || meter["claude"][0].Label != "5h" || meter["claude"][2].Label != "Fable only" || len(meter["gemini"]) != 1 || meter["codex"][0].UsedPercent != 11 {
		t.Fatalf("meter = %#v", meter)
	}
	_, err = ReadCodexBar(context.Background(), func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("not installed")
	})
	if err == nil {
		t.Fatal("missing CodexBar must be distinguishable from a zero-percent meter")
	}
}

func TestFormatSeatsHasNoCrossPoolAggregate(t *testing.T) {
	summaries, err := Aggregate([]envelope.Envelope{fixtureEnvelope(t, "codex-envelope.json")}, defaultBook(t))
	if err != nil {
		t.Fatal(err)
	}
	output := FormatSeats(summaries, nil)
	if strings.Contains(strings.ToLower(output), "total") {
		t.Fatalf("D1 forbids a cross-pool aggregate row:\n%s", output)
	}
	if !strings.Contains(output, "orchestrator  counted in the 5h row above") {
		t.Fatalf("D2 context line missing:\n%s", output)
	}
	if !strings.Contains(output, "unknown") {
		t.Fatalf("absent CodexBar must render unknown:\n%s", output)
	}
}

func fixtureEnvelope(t *testing.T, name string) envelope.Envelope {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var env envelope.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatal(err)
	}
	return env
}

func defaultBook(t *testing.T) Pricebook {
	t.Helper()
	book, err := DecodePricebook(embeddedPricebook)
	if err != nil {
		t.Fatal(err)
	}
	return book
}

func summaryFor(t *testing.T, summaries []Summary, pool string) Summary {
	t.Helper()
	for _, summary := range summaries {
		if summary.Pool == pool {
			return summary
		}
	}
	t.Fatalf("pool %q was not returned", pool)
	return Summary{}
}

func closeEnough(got, want float64) bool { return math.Abs(got-want) < 0.0001 }

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func containsPrefix(values []string, want string) bool {
	for _, value := range values {
		if strings.HasPrefix(value, want) {
			return true
		}
	}
	return false
}

func TestUnmeasuredTurnLeavesMeasuredTurnsAsAFloor(t *testing.T) {
	book := defaultBook(t)
	measured := fixtureEnvelope(t, "codex-envelope.json")
	failed := measured
	failed.Usage = envelope.Usage{Availability: envelope.UsageCaptureFailed}

	summaries, err := Aggregate([]envelope.Envelope{measured, measured, failed}, book)
	if err != nil {
		t.Fatal(err)
	}
	got := summaryFor(t, summaries, "codex")

	if got.Turns != 3 || got.MeasuredTurns != 2 || got.UnmeasuredTurns != 1 {
		t.Fatalf("coverage = %d/%d measured (%d unmeasured), want 2/3 with 1 unmeasured", got.MeasuredTurns, got.Turns, got.UnmeasuredTurns)
	}
	if got.InputOutput.Value != 2*137890 {
		t.Fatalf("in+out = %d, want the two measured turns still summed", got.InputOutput.Value)
	}
	if got.InputOutput.Known() || !got.InputOutput.Floor() || got.InputOutput.Empty() {
		t.Fatalf("in+out state = %#v, want a floor: not a complete total, not an absence", got.InputOutput)
	}
	if !closeEnough(got.Weighted.Value, 2*212565.2) || !got.Weighted.Floor() {
		t.Fatalf("weighted = %v (floor=%v), want both measured turns retained", got.Weighted.Value, got.Weighted.Floor())
	}
	if !closeEnough(got.BurnUnits.Value, 2*531413) || !got.BurnUnits.Floor() {
		t.Fatalf("bu = %v (floor=%v), want both measured turns retained", got.BurnUnits.Value, got.BurnUnits.Floor())
	}
	if !contains(got.Flags, "usage capture_failed") {
		t.Fatalf("flags = %q, want the unmeasured turn still named", got.Flags)
	}

	output := FormatBead("sample0139", summaries)
	if !strings.Contains(output, "2/3") {
		t.Fatalf("bead report must print the coverage denominator:\n%s", output)
	}
	if !strings.Contains(output, "≥275.8") {
		t.Fatalf("bead report must print the sum as a marked floor, not unknown:\n%s", output)
	}
}

func TestEverySeatTurnUnmeasuredStillRendersUnknown(t *testing.T) {
	failed := fixtureEnvelope(t, "codex-envelope.json")
	failed.Usage = envelope.Usage{Availability: envelope.UsageCaptureFailed}

	summaries, err := Aggregate([]envelope.Envelope{failed}, defaultBook(t))
	if err != nil {
		t.Fatal(err)
	}
	got := summaryFor(t, summaries, "codex")
	if !got.InputOutput.Empty() || got.InputOutput.Floor() {
		t.Fatalf("in+out state = %#v, want an absence rather than a floor", got.InputOutput)
	}
	if formatQuantity(got.InputOutput) != "unknown" || formatBurnUnits(got) != "unknown" {
		t.Fatalf("all-unmeasured seat rendered %q / %q, want unknown", formatQuantity(got.InputOutput), formatBurnUnits(got))
	}
	if formatCoverage(got) != "0/1" {
		t.Fatalf("coverage = %q, want 0/1", formatCoverage(got))
	}
}

func TestEmptySeatRendersZeroNotUnknown(t *testing.T) {
	summaries, err := Aggregate([]envelope.Envelope{fixtureEnvelope(t, "codex-envelope.json")}, defaultBook(t))
	if err != nil {
		t.Fatal(err)
	}
	got := summaryFor(t, summaries, "gemini")
	if formatQuantity(got.InputOutput) != "0.0" || formatCoverage(got) != "0/0" {
		t.Fatalf("idle seat = %q coverage %q, want 0.0 and 0/0", formatQuantity(got.InputOutput), formatCoverage(got))
	}
}
