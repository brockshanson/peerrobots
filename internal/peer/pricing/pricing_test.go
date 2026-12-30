package pricing

import (
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func i64(v int64) *int64   { return &v }
func str(s string) *string { return &s }

var readAt = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

func TestOf_PanelVoices(t *testing.T) {
	codex := envelope.Usage{Availability: envelope.UsageReported, Input: i64(118452), Output: i64(4278), Thinking: i64(2565), CacheRead: i64(83200), CacheWrite: i64(0)}
	c := Of("codex", envelope.Model{Requested: "gpt-5.6-terra", Observed: str("gpt-5.6-terra")}, codex, readAt)
	if c.Tokens == nil || *c.Tokens != 122730 {
		t.Fatalf("codex tokens = %v, want 122730 (input incl. cache + output incl. reasoning)", c.Tokens)
	}
	if c.ChargedMicros != nil {
		t.Fatalf("codex charged_micros must stay null, got %d", *c.ChargedMicros)
	}
	wantBasis := PricebookBasis("2026-11-07")
	if c.ListEquivalentMicros == nil || *c.ListEquivalentMicros != 138480 || c.ListBasis == nil || *c.ListBasis != wantBasis || c.Pricebook == nil || c.Pricebook.Model != "gpt-5.6-terra" || c.Pricebook.RatesAsOf != "2026-11-07" {
		t.Fatalf("codex list-equivalent = %+v basis %v pricebook %+v", c.ListEquivalentMicros, c.ListBasis, c.Pricebook)
	}

	gemini := envelope.Usage{Availability: envelope.UsageReported, Input: i64(9482), Output: i64(5419), Thinking: i64(4178), CacheRead: i64(0)}
	g := Of("gemini", envelope.Model{Requested: "gemini-3.8-flash-medium"}, gemini, readAt)
	if g.Tokens == nil || *g.Tokens != 14901 || g.ListEquivalentMicros == nil || *g.ListEquivalentMicros != 54866 || g.Pricebook == nil || g.Pricebook.Model != "gemini-3.8-flash-medium" {
		t.Fatalf("gemini = tokens %v list-equivalent %+v", g.Tokens, g)
	}

	basis := envelope.BasisProviderReported
	claude := envelope.Usage{Availability: envelope.UsageReported, Input: i64(4), Output: i64(3347), CacheRead: i64(9054), CacheWrite: i64(5308), ListEquivalentMicros: i64(111230), ListBasis: &basis}
	k := Of("claude", envelope.Model{Requested: "claude-opus-5-5"}, claude, readAt)
	if k.Tokens == nil || *k.Tokens != 17713 {
		t.Fatalf("claude tokens = %v, want 17713 (input + cache_read + cache_write + output)", k.Tokens)
	}
	if k.ListEquivalentMicros == nil || *k.ListEquivalentMicros != 111230 || k.ListBasis == nil || *k.ListBasis != envelope.BasisProviderReported || k.Pricebook != nil {
		t.Fatalf("claude must carry its provider figure untouched and no pricebook detail: %+v", k)
	}
}

func TestOf_HonestAbsence(t *testing.T) {
	for name, tc := range map[string]struct {
		seat  string
		model string
		usage envelope.Usage
	}{
		"unreported":     {"codex", "gpt-5.6-terra", envelope.UnreportedUsage()},
		"capture failed": {"codex", "gpt-5.6-terra", envelope.CaptureFailedUsage()},
		"unknown seat":   {"mystery", "gpt-5.6-terra", envelope.Usage{Availability: envelope.UsageReported, Input: i64(1), Output: i64(1)}},
		"missing output": {"codex", "gpt-5.6-terra", envelope.Usage{Availability: envelope.UsageReported, Input: i64(1)}},
	} {
		t.Run(name, func(t *testing.T) {
			c := Of(tc.seat, envelope.Model{Requested: tc.model}, tc.usage, readAt)
			if c.Tokens != nil || c.ListEquivalentMicros != nil {
				t.Fatalf("no counters must mean no total and no estimate, got %+v", c)
			}
		})
	}
	u := envelope.Usage{Availability: envelope.UsageReported, Input: i64(10), Output: i64(10)}
	if c := Of("codex", envelope.Model{Requested: "gpt-9-unpriced"}, u, readAt); c.Tokens == nil || c.ListEquivalentMicros != nil {
		t.Fatalf("an unpriced model keeps its token total and gets no estimate: %+v", c)
	}
}

func TestOf_CopilotWithholdsTokenPriceEvenIfCountersAppear(t *testing.T) {
	u := envelope.Usage{Availability: envelope.UsageReported, Input: i64(10), Output: i64(10), Billing: envelope.Billing{Mode: envelope.BillingCredits, Evidence: envelope.EvidenceUsageReport, Observed: "fixture"}}
	c := Of("copilot", envelope.Model{Requested: "gpt-5.6-terra"}, u, readAt)
	if c.Tokens == nil || *c.Tokens != 20 {
		t.Fatalf("copilot token total = %v, want reported counters retained", c.Tokens)
	}
	if c.ListEquivalentMicros != nil || c.Pricebook != nil || c.EstimateWithheld == nil || *c.EstimateWithheld != WithheldAICredits {
		t.Fatalf("copilot must not invent a token price for premium-request or AI-credit billing: %+v", c)
	}
}

func pinExpiringRow(t *testing.T) string {
	t.Helper()
	const model = "fixture-expiring"
	Rates[model] = Rate{Input: 4, CachedInput: 0.4, Output: 20, AsOf: "2026-11-07", ValidUntil: "2026-11-30", Source: "fixture"}
	t.Cleanup(func() { delete(Rates, model) })
	return model
}

func TestOf_StaleRatesAreWithheld(t *testing.T) {
	u := envelope.Usage{Availability: envelope.UsageReported, Input: i64(1000), Output: i64(1000)}
	m := envelope.Model{Requested: pinExpiringRow(t)}
	if c := Of("codex", m, u, time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)); c.ListEquivalentMicros == nil {
		t.Fatal("a row is valid through its last day")
	}
	if c := Of("codex", m, u, time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)); c.ListEquivalentMicros != nil || c.Tokens == nil {
		t.Fatalf("past ValidUntil the estimate must be null and the tokens kept: %+v", c)
	}
}

func TestRates_AreDatedAndBounded(t *testing.T) {
	for model, r := range Rates {
		asOf, err1 := time.Parse("2006-01-02", r.AsOf)
		until, err2 := time.Parse("2006-01-02", r.ValidUntil)
		if err1 != nil || err2 != nil || r.Source == "" {
			t.Fatalf("%s: AsOf/ValidUntil must be dates and Source set: %+v", model, r)
		}
		if until.Sub(asOf) > maxRateAge {
			t.Fatalf("%s: ValidUntil %s is more than %v after AsOf %s", model, r.ValidUntil, maxRateAge, r.AsOf)
		}
		if r.Input <= 0 || r.Output <= 0 || r.CachedInput < 0 || r.CachedInput > r.Input {
			t.Fatalf("%s: implausible rates %+v", model, r)
		}
	}
}

func TestDefaultModels_HaveARate(t *testing.T) {
	u := envelope.Usage{Availability: envelope.UsageReported, Input: i64(1), Output: i64(1)}
	for seat, model := range map[string]string{"codex": codex.DefaultModel, "gemini": gemini.DefaultModel} {
		if c := Of(seat, envelope.Model{Requested: model}, u, time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)); c.ListEquivalentMicros == nil {
			t.Errorf("%s asks for %s by default, which Rates does not price: %v", seat, model, *c.EstimateWithheld)
		}
	}
}

func TestConventions_CoverEverySeat(t *testing.T) {
	for _, seat := range askseat.Seats {
		if _, ok := conventions[seat]; !ok {
			t.Errorf("seat %q has no token-counting convention in pricing.conventions", seat)
		}
	}
}

func TestOf_WithheldSaysWhy(t *testing.T) {
	reported := func(in, out int64) envelope.Usage {
		return envelope.Usage{Availability: envelope.UsageReported, Input: i64(in), Output: i64(out)}
	}
	providerBasis := envelope.BasisProviderReported
	expiring := pinExpiringRow(t)
	for _, tc := range []struct {
		name, seat, model string
		usage             envelope.Usage
		at                time.Time
		want              string
	}{
		{"priced", "codex", "gpt-5.6-terra", reported(10, 10), readAt, ""},
		{"provider figure", "claude", "claude-opus-5-5", envelope.Usage{Availability: envelope.UsageReported, Input: i64(1), Output: i64(1), ListEquivalentMicros: i64(5), ListBasis: &providerBasis}, readAt, ""},
		{"no counters", "codex", "gpt-5.6-terra", envelope.UnreportedUsage(), readAt, WithheldNoUsage},
		{"unknown seat", "mystery", "gpt-5.6-terra", reported(1, 1), readAt, WithheldNoUsage},
		{"unpriced model", "codex", "gpt-9-unpriced", reported(1, 1), readAt, WithheldNoRate},
		{"expired row", "codex", expiring, reported(1, 1), time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC), WithheldRatesExpired},
		{"separate cache write", "claude", "gpt-5.6-terra", envelope.Usage{Availability: envelope.UsageReported, Input: i64(1), Output: i64(1), CacheWrite: i64(3)}, readAt, WithheldCacheWriteUnpriced},
		{"AI credits", "copilot", "mai-code-2-flash", envelope.Usage{Availability: envelope.UsageReported, Input: i64(1), Output: i64(1), Billing: envelope.Billing{Mode: envelope.BillingCredits, Evidence: envelope.EvidenceUsageReport, Observed: "fixture"}}, readAt, WithheldAICredits},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Of(tc.seat, envelope.Model{Requested: tc.model}, tc.usage, tc.at)
			if tc.want == "" {
				if c.ListEquivalentMicros == nil || c.EstimateWithheld != nil {
					t.Fatalf("want a list-equivalent figure and no withheld reason, got %+v", c)
				}
				return
			}
			if c.ListEquivalentMicros != nil || c.EstimateWithheld == nil || *c.EstimateWithheld != tc.want {
				t.Fatalf("want list-equivalent null with reason %q, got %+v reason %v", tc.want, c.ListEquivalentMicros, c.EstimateWithheld)
			}
		})
	}
}

func TestNotices_WarnBeforeAndAfter(t *testing.T) {
	expiring := pinExpiringRow(t)
	sol := func(ns []RateNotice) *RateNotice {
		for i := range ns {
			if ns[i].Model == expiring {
				return &ns[i]
			}
		}
		return nil
	}
	if n := sol(Notices(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC))); n != nil {
		t.Fatalf("16 days before sol's end must not warn yet: %+v", n)
	}
	if n := sol(Notices(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))); n == nil || n.Expired || n.ValidUntil != "2026-11-30" {
		t.Fatalf("10 days before sol's end must warn, not yet expired: %+v", n)
	}
	if n := sol(Notices(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))); n == nil || !n.Expired {
		t.Fatalf("after sol's end the notice must say expired: %+v", n)
	}
	if ns := Notices(time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)); ns == nil {
		t.Fatal("Notices must return an empty list, not nil, so --json carries []")
	}
}

func TestOf_CopilotCompleteAICreditsPriceAtTheSourcedRate(t *testing.T) {
	usage := func(status string) envelope.Usage {
		return envelope.Usage{
			Availability:   envelope.UsageReported,
			Billing:        envelope.Billing{Mode: envelope.BillingCredits},
			ProviderBilled: &envelope.ProviderBilled{Unit: envelope.BilledUnitAICredit, NanoAmount: 35_310_000, Status: status},
		}
	}
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	got := Of("copilot", envelope.Model{}, usage(envelope.BilledStatusComplete), now)
	if got.ListEquivalentMicros == nil || *got.ListEquivalentMicros != 353 || got.ListBasis == nil || *got.ListBasis != "pricebook@"+CopilotAICreditRateSourceDate {
		t.Fatalf("complete 0.03531 AI credits at $0.01 = %+v, want 353 micros at pricebook@%s", got, CopilotAICreditRateSourceDate)
	}
	if got.ChargedMicros != nil {
		t.Fatalf("a list-price estimate must not become a charge: %+v", got)
	}
	partial := Of("copilot", envelope.Model{}, usage("partial"), now)
	if partial.ListEquivalentMicros != nil || partial.EstimateWithheld == nil || *partial.EstimateWithheld != WithheldAICredits {
		t.Fatalf("a partial AI-credit report must be withheld, got %+v", partial)
	}
}

func TestOf_CopilotTokenTotalCountsUncachedInputPlusCacheReads(t *testing.T) {
	in, out, cache := int64(7361), int64(209), int64(13824)
	u := envelope.Usage{Availability: envelope.UsageReported, Input: &in, Output: &out, CacheRead: &cache, Billing: envelope.Billing{Mode: envelope.BillingCredits}}
	got := Of("copilot", envelope.Model{}, u, time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))
	if got.Tokens == nil || *got.Tokens != in+cache+out {
		t.Fatalf("copilot tokens = %v, want %d: the driver records uncached input (tokenDetails.input), so cache reads add to it", got.Tokens, in+cache+out)
	}
}
