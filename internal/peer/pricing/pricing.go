// Package pricing turns a stored envelope.Usage into the read-time cost
// summary every result object carries.
//
// Always report tokens. For charged/list-equivalent money, the envelope
// itself is the source of truth: a driver that captured a
// provider's own cost figure (claude's total_cost_usd) already wrote it
// into usage.list_equivalent_micros (basis provider_reported) and
// usage.charged_micros (0 only on an OBSERVED subscription, else null).
// Of() passes those straight through. Only when the envelope carries NO
// list-equivalent figure at all (codex, gemini: no provider cost to copy)
// does this package compute one itself, from the token counters, against
// its own built-in rate table — a SHADOW price (what the same tokens
// would cost on the vendor's metered API, which is not how codex/gemini's
// ChatGPT/Google oauth subscriptions bill), basis "pricebook@<AsOf
// date>". That computed figure is never written back into an envelope:
// rates rot while stored records are hashed, so a stale table would write
// a confidently wrong number into a durable record. Computing it at READ
// time means correcting a rate needs a release, never a rewrite of stored
// records.
package pricing

import (
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

// PricebookBasis formats the list_basis value this package writes when IT
// computed the list-equivalent figure from its own rate table, as opposed
// to copying a provider-reported one: schemas/envelope.v1.json's
// "pricebook@<id>" pattern, keyed by the priced row's AsOf date so a
// consumer can tell which rate vintage produced a given number.
func PricebookBasis(asOf string) string { return "pricebook@" + asOf }

// Cost is the `cost` object on `peer result --json`, `peer ask --json`,
// `peer nudge --json` and their MCP structuredContent (one object) — the
// same three-way split as envelope.Usage (billing / charged / list), plus
// the token total neither field carries alone.
type Cost struct {
	// Tokens is every token the turn processed, normalized across seats:
	// input including cached input, plus output including reasoning. A
	// panel total is the sum of these. Null when usage was not reported or
	// the seat's counting convention is unknown.
	Tokens *int64 `json:"tokens"`
	// Billing is envelope.Usage.Billing, copied through unchanged.
	Billing envelope.Billing `json:"billing"`
	// ChargedMicros is envelope.Usage.ChargedMicros, copied through
	// unchanged — this package never derives a charge.
	ChargedMicros *int64 `json:"charged_micros"`
	// ListEquivalentMicros is the envelope's own captured figure when it
	// has one (basis provider_reported), or this package's own pricebook
	// estimate when it does not. Null when neither is available.
	ListEquivalentMicros *int64 `json:"list_equivalent_micros"`
	// ListBasis is provider_reported, PricebookBasis(asOf), or null —
	// never set when ListEquivalentMicros is null, and vice versa.
	ListBasis *string `json:"list_basis"`
	// Pricebook is the rate row that produced ListEquivalentMicros, only
	// when ListBasis names this package's own table rather than a
	// provider figure.
	Pricebook *PricebookDetail `json:"pricebook,omitempty"`
	// EstimateWithheld says why ListEquivalentMicros is null, as one of
	// the Withheld* codes; null exactly when ListEquivalentMicros is set.
	EstimateWithheld *string `json:"estimate_withheld"`
}

// PricebookDetail names the rate row behind a pricebook-basis estimate.
type PricebookDetail struct {
	Model     string `json:"model"`
	RatesAsOf string `json:"rates_as_of"`
	Source    string `json:"source"`
}

// Why ListEquivalentMicros is null. A closed set, mirrored as an enum in
// schemas/peer-result.v1.json; a new reason is a schema change.
const (
	// WithheldNoUsage: no usable counters, or the seat's counting
	// convention is unknown, so there is nothing to price.
	WithheldNoUsage = "no_usage"
	// WithheldNoRate: the model has no row in Rates.
	WithheldNoRate = "no_rate"
	// WithheldRatesExpired: the model's row is past ValidUntil. Updating
	// peer brings fresh rates.
	WithheldRatesExpired = "rates_expired"
	// WithheldCacheWriteUnpriced: the turn wrote cache billed apart from
	// input, which no row prices; under-pricing it would be worse.
	WithheldCacheWriteUnpriced = "cache_write_unpriced"
	// WithheldAICredits says a provider reported AI credits, which are a
	// billed unit but not a sourced USD rate.
	WithheldAICredits = "ai_credits_no_usd_rate"
)

// GitHub documents 1 AI credit = $0.01 USD (models-and-pricing and
// usage-based-billing pages, read 2026-12-06 by one WebFetch pass).
const (
	CopilotAICreditRateSourceURL  = "https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing"
	CopilotAICreditRateSourceDate = "2026-12-06"
)

var CopilotAICreditUSDMicros = func() *int64 { v := int64(10_000); return &v }()

// Rate is one model's standard-tier list price in USD per million tokens,
// which is numerically micro-USD per token.
type Rate struct {
	Input, CachedInput, Output float64
	AsOf                       string
	// ValidUntil is the last day this row may price anything: a promotion's
	// end, or AsOf plus maxRateAge. After it the estimate is withheld
	// (null) rather than computed from a stale row.
	ValidUntil string
	Source     string
}

const maxRateAge = 90 * 24 * time.Hour

// Rates is the whole price list. To refresh it, read each Source page, set
// the numbers, set AsOf to the read date and ValidUntil to the promotion's
// end or AsOf + 90 days, and run this package's tests. To price a new
// model, add a row; nothing else in peer changes.
//
// Rates were read from the vendors' pricing pages by one WebFetch pass per
// AsOf date (single-custodian: spot-check before a decision rests on a
// figure). Short-context tier only: OpenAI's long-context rates apply above
// 272k input tokens in ONE request, and a seat's per-request prefix is far
// below that (input_volume_probe_test.go). 2026-12-21: the 3.6/3.8 Flash rows
// carry the 2027-01-01 rates, so before then they read 2x the promo price;
// gemini-4-hydrogen is flat-rate, implicit caching only.
var Rates = map[string]Rate{
	"gpt-6.2-sol":       {Input: 2.00, CachedInput: 0.10, Output: 10.00, AsOf: "2026-12-28", ValidUntil: "2027-03-28", Source: openAIPricing},
	"gpt-6.1-terra":     {Input: 1.00, CachedInput: 0.05, Output: 5.00, AsOf: "2026-12-28", ValidUntil: "2027-03-28", Source: openAIPricing},
	"gpt-5.6-sol":       {Input: 5.00, CachedInput: 0.50, Output: 30.00, AsOf: "2026-12-06", ValidUntil: "2027-03-06", Source: openAIPricing},
	"gpt-5.6-terra":     {Input: 2.00, CachedInput: 0.20, Output: 12.00, AsOf: "2026-11-07", ValidUntil: "2027-02-05", Source: openAIPricing},
	"gpt-5.6-luna":      {Input: 0.20, CachedInput: 0.02, Output: 1.20, AsOf: "2026-11-07", ValidUntil: "2027-02-05", Source: openAIPricing},
	"gpt-6.3-astra":     {Input: 8.00, CachedInput: 0.40, Output: 40.00, AsOf: "2026-12-11", ValidUntil: "2027-03-11", Source: openAIPricing},
	"gemini-3.6-flash":  {Input: 1.50, CachedInput: 0.15, Output: 7.50, AsOf: "2026-12-21", ValidUntil: "2027-03-21", Source: geminiPricingAIStudio},
	"gemini-3.8-flash":  {Input: 1.50, CachedInput: 0.15, Output: 7.50, AsOf: "2026-12-21", ValidUntil: "2027-03-21", Source: geminiPricingAIStudio},
	"gemini-4-hydrogen": {Input: 1.50, CachedInput: 0.075, Output: 7.50, AsOf: "2026-12-06", ValidUntil: "2027-03-06", Source: geminiPricingAIStudio},
}

const (
	openAIPricing         = "https://developers.openai.com/api/docs/pricing"
	geminiPricingAIStudio = "https://aistudio.google.com/docs/pricing"
)

// conventions says how each seat counts tokens and whether this package may price them (Copilot bills premium requests/credits, never token-derived); a seat missing here gets no estimate rather than a wrong one, enforced by TestConventions_CoverEverySeat.
type tokenConvention struct {
	inputIncludesCache bool
	priceFromTokens    bool
}

var conventions = map[string]tokenConvention{
	"codex":   {inputIncludesCache: true, priceFromTokens: true},
	"gemini":  {inputIncludesCache: true, priceFromTokens: true},
	"claude":  {inputIncludesCache: false, priceFromTokens: true},
	"copilot": {inputIncludesCache: false, priceFromTokens: false},
}

type counts struct {
	uncached, cachedRead, cacheWrite, output int64
}

func (n counts) total() int64 { return n.uncached + n.cachedRead + n.cacheWrite + n.output }

func normalize(seat string, u envelope.Usage) (counts, tokenConvention, bool) {
	conv, known := conventions[seat]
	if !known || u.Availability != envelope.UsageReported || u.Input == nil || u.Output == nil {
		return counts{}, tokenConvention{}, false
	}
	if !conv.inputIncludesCache {
		return counts{uncached: *u.Input, cachedRead: val(u.CacheRead), cacheWrite: val(u.CacheWrite), output: *u.Output}, conv, true
	}
	cached := min(val(u.CacheRead), *u.Input)
	return counts{uncached: *u.Input - cached, cachedRead: cached, output: *u.Output}, conv, true
}

// Of summarizes one turn's usage. now is the read time, for rate validity.
// Of summarizes one turn's usage for display: tokens, plus the
// billing/charged/list-equivalent split, with this package filling in a
// pricebook estimate only where the envelope itself captured no
// list-equivalent figure.
func Of(seat string, model envelope.Model, u envelope.Usage, now time.Time) Cost {
	c := Cost{Billing: u.Billing, ChargedMicros: u.ChargedMicros}
	n, conv, ok := normalize(seat, u)
	if ok {
		total := n.total()
		c.Tokens = &total
	}
	if u.ListEquivalentMicros != nil {
		c.ListEquivalentMicros = u.ListEquivalentMicros
		c.ListBasis = u.ListBasis
		return c
	}
	var why string
	if u.Billing.Mode == envelope.BillingCredits {
		c.ListEquivalentMicros, c.ListBasis, c.Pricebook, why = aiCreditEstimate(u.ProviderBilled)
	} else if !ok {
		why = WithheldNoUsage
	} else if !conv.priceFromTokens {
		why = WithheldNoRate
	} else {
		var detail *PricebookDetail
		c.ListEquivalentMicros, c.ListBasis, detail, why = estimate(modelName(model), n, now)
		c.Pricebook = detail
	}
	if c.ListEquivalentMicros == nil {
		c.EstimateWithheld = &why
	}
	return c
}

func aiCreditEstimate(b *envelope.ProviderBilled) (*int64, *string, *PricebookDetail, string) {
	if b == nil || b.Unit != envelope.BilledUnitAICredit || b.Status != envelope.BilledStatusComplete || CopilotAICreditUSDMicros == nil {
		return nil, nil, nil, WithheldAICredits
	}
	m := (b.NanoAmount**CopilotAICreditUSDMicros + 500_000_000) / 1_000_000_000
	basis := PricebookBasis(CopilotAICreditRateSourceDate)
	return &m, &basis, &PricebookDetail{Model: "copilot-ai-credit", RatesAsOf: CopilotAICreditRateSourceDate, Source: CopilotAICreditRateSourceURL}, ""
}

// A rate row has no cache-write price, so a turn that wrote cache
// separately is not priced rather than under-priced.
func estimate(model string, n counts, now time.Time) (micros *int64, basis *string, detail *PricebookDetail, withheld string) {
	rate, why := rateFor(model, now)
	if why != "" {
		return nil, nil, nil, why
	}
	if n.cacheWrite > 0 {
		return nil, nil, nil, WithheldCacheWriteUnpriced
	}
	m := int64(float64(n.uncached)*rate.Input + float64(n.cachedRead)*rate.CachedInput + float64(n.output)*rate.Output + 0.5)
	b := PricebookBasis(rate.AsOf)
	return &m, &b, &PricebookDetail{Model: model, RatesAsOf: rate.AsOf, Source: rate.Source}, ""
}

func modelName(m envelope.Model) string {
	if m.Observed != nil && *m.Observed != "" {
		return *m.Observed
	}
	return m.Requested
}

func rateFor(model string, now time.Time) (Rate, string) {
	r, ok := Rates[model]
	if !ok {
		for _, suffix := range []string{"-minimal", "-low", "-medium", "-high"} {
			if base, cut := strings.CutSuffix(model, suffix); cut {
				r, ok = Rates[base]
				break
			}
		}
	}
	if !ok {
		return Rate{}, WithheldNoRate
	}
	if expired(r, now) {
		return Rate{}, WithheldRatesExpired
	}
	return r, ""
}

func expired(r Rate, now time.Time) bool {
	until, err := time.Parse("2006-01-02", r.ValidUntil)
	return err != nil || now.After(until.Add(24*time.Hour))
}

// RateNotice is a rate row that has expired or will within the window
// `peer doctor` looks ahead, so estimates going null is announced in advance.
type RateNotice struct {
	Model      string `json:"model"`
	ValidUntil string `json:"valid_until"`
	Expired    bool   `json:"expired"`
}

// NoticeWindow is how far ahead `peer doctor` warns about a row's end.
const NoticeWindow = 14 * 24 * time.Hour

// Notices lists rows that are expired or end within NoticeWindow of now,
// sorted by model so the report is stable.
func Notices(now time.Time) []RateNotice {
	out := []RateNotice{}
	for model, r := range Rates {
		if expired(r, now) {
			out = append(out, RateNotice{Model: model, ValidUntil: r.ValidUntil, Expired: true})
		} else if expired(r, now.Add(NoticeWindow)) {
			out = append(out, RateNotice{Model: model, ValidUntil: r.ValidUntil})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

func val(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
