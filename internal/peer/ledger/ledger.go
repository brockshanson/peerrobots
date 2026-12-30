package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

var pools = seats.Default().LedgerPools()

var legacySeatAliases = map[string]string{
	"claude-consult": "claude",
}

func normalizeSeatPool(seat string) string {
	if canonical, ok := legacySeatAliases[seat]; ok {
		return canonical
	}
	return seat
}

func isHistoricalHarnessEnvelope(seat string, driverTier string) bool {
	return seat == "claude" && driverTier == "session"
}

type QueryOptions struct {
	Root  string
	Since *time.Time
}

// Quantity accumulates one field across a seat's turns while keeping the
// denominator it was summed over. Measured and Unmeasured count TURNS, not
// tokens: a turn either contributed to Value or could not be measured at all.
// Known is therefore derived, never latched — one unmeasured turn makes the
// sum a floor, it does not discard the turns beside it.
type Quantity struct {
	Value      int64 `json:"value"`
	Measured   int   `json:"measured"`
	Unmeasured int   `json:"unmeasured"`
}

// Known reports whether Value is a complete total for every turn in the
// window. When it is false, Value is still a lower bound over Measured turns.
func (q Quantity) Known() bool { return q.Unmeasured == 0 }

// Floor reports the middle state the latch used to erase: some turns were
// measured and some were not, so Value is a real lower bound rather than an
// absence of any answer.
func (q Quantity) Floor() bool { return q.Unmeasured > 0 && q.Measured > 0 }

// Empty reports that nothing was measurable, so Value carries no information.
func (q Quantity) Empty() bool { return q.Measured == 0 && q.Unmeasured > 0 }

func (q *Quantity) measured(value int64) {
	q.Value += value
	q.Measured++
}

func (q *Quantity) unmeasured() { q.Unmeasured++ }

// DecimalQuantity is Quantity for derived, non-integral values.
type DecimalQuantity struct {
	Value      float64 `json:"value"`
	Measured   int     `json:"measured"`
	Unmeasured int     `json:"unmeasured"`
}

func (q DecimalQuantity) Known() bool { return q.Unmeasured == 0 }
func (q DecimalQuantity) Floor() bool { return q.Unmeasured > 0 && q.Measured > 0 }
func (q DecimalQuantity) Empty() bool { return q.Measured == 0 && q.Unmeasured > 0 }

func (q *DecimalQuantity) measured(value float64) {
	q.Value += value
	q.Measured++
}

func (q *DecimalQuantity) unmeasured() { q.Unmeasured++ }

// Summary is one pool's attributed consumption. Weighted and BurnUnits are
// deliberately distinct: the latter exists only where the pool has a
// published intra-pool multiplier.
type Summary struct {
	Pool        string `json:"pool"`
	Engagements int    `json:"engagements"`
	Turns       int    `json:"turns"`
	// MeasuredTurns and UnmeasuredTurns partition Turns by whether the
	// provider reported usage at all. They are the headline denominator for
	// the whole row; individual fields carry their own, finer counts.
	MeasuredTurns   int             `json:"measured_turns"`
	UnmeasuredTurns int             `json:"unmeasured_turns"`
	InputOutput     Quantity        `json:"input_output"`
	CacheRead       Quantity        `json:"cache_read"`
	CacheWrite      Quantity        `json:"cache_write"`
	Thinking        Quantity        `json:"thinking"`
	Weighted        DecimalQuantity `json:"weighted"`
	BurnUnits       DecimalQuantity `json:"burn_units"`
	BurnUnitsNA     bool            `json:"burn_units_na"`
	// AICreditsNano preserves Copilot's integer denomination until human rendering.
	AICreditsNano      Quantity        `json:"ai_credits_nano"`
	PremiumRequestCost DecimalQuantity `json:"premium_request_cost"`
	Flags              []string        `json:"flags"`
}

type state struct {
	summary     Summary
	engagements map[string]struct{}
	flags       map[string]struct{}
}

func newState(pool string) *state {
	return &state{
		summary: Summary{
			Pool:        pool,
			Flags:       make([]string, 0),
			BurnUnitsNA: pool != "codex",
		},
		engagements: make(map[string]struct{}),
		flags:       make(map[string]struct{}),
	}
}

func (s *state) flag(message string) { s.flags[message] = struct{}{} }

func (s *state) finish() Summary {
	s.summary.Engagements = len(s.engagements)
	for flag := range s.flags {
		s.summary.Flags = append(s.summary.Flags, flag)
	}
	sort.Strings(s.summary.Flags)
	return s.summary
}

// Seats walks envelopes only. It does not consult or mutate the registry.
func Seats(opts QueryOptions) ([]Summary, error) {
	book, err := LoadPricebook(opts.Root)
	if err != nil {
		return nil, err
	}
	envelopes, err := readEnvelopes(opts.Root, opts.Since)
	if err != nil {
		return nil, err
	}
	if len(envelopes) == 0 {
		return make([]Summary, 0), nil
	}
	return Aggregate(envelopes, book)
}

// Bead screens captured turns associated with beadID by their existing,
// read-only registry rows. Envelopes with no row are not attributable to a
// bead and are therefore excluded rather than guessed at.
func Bead(opts QueryOptions, beadID string) ([]Summary, error) {
	book, err := LoadPricebook(opts.Root)
	if err != nil {
		return nil, err
	}
	envelopes, err := readEnvelopes(opts.Root, opts.Since)
	if err != nil {
		return nil, err
	}
	selected := make([]envelope.Envelope, 0, len(envelopes))
	registryRoot := filepath.Join(opts.Root, "registry")
	for _, env := range envelopes {
		row, err := registry.LoadForReading(registryRoot, env.EngagementID)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("ledger: read registry row for %s: %w", env.EngagementID, err)
		}
		if row.BeadID != nil && *row.BeadID == beadID {
			selected = append(selected, env)
		}
	}
	if len(selected) == 0 {
		return make([]Summary, 0), nil
	}
	return Aggregate(selected, book)
}

// Aggregate converts per-turn records to isolated pool summaries. It omits
// unknown seats: they cannot honestly be mapped to one of the three quota
// pools, and no orchestrator row is synthesized.
func Aggregate(envelopes []envelope.Envelope, book Pricebook) ([]Summary, error) {
	states := make(map[string]*state, len(pools))
	for _, pool := range pools {
		states[pool] = newState(pool)
	}
	for _, env := range envelopes {
		if isHistoricalHarnessEnvelope(env.Seat, env.DriverTier) {
			continue
		}
		s, ok := states[normalizeSeatPool(env.Seat)]
		if !ok {
			continue
		}
		s.engagements[env.EngagementID] = struct{}{}
		s.summary.Turns++
		if err := s.add(env, book); err != nil {
			return nil, err
		}
	}

	result := make([]Summary, 0, len(pools))
	for _, pool := range pools {
		result = append(result, states[pool].finish())
	}
	return result, nil
}

func (s *state) add(env envelope.Envelope, book Pricebook) error {
	hasProviderBilled := s.summary.Pool == "copilot" && env.Usage.ProviderBilled != nil
	hasUsableProviderBilled := hasProviderBilled && env.Usage.ProviderBilled.Status != envelope.BilledStatusUnavailable
	if hasProviderBilled {
		s.addProviderBilled(*env.Usage.ProviderBilled)
	}
	if env.Usage.Availability != envelope.UsageReported && !hasUsableProviderBilled {
		s.summary.UnmeasuredTurns++
		s.summary.InputOutput.unmeasured()
		s.summary.CacheRead.unmeasured()
		s.summary.CacheWrite.unmeasured()
		s.summary.Thinking.unmeasured()
		s.summary.Weighted.unmeasured()
		if !s.summary.BurnUnitsNA {
			s.summary.BurnUnits.unmeasured()
		}
		s.flag("usage " + string(env.Usage.Availability))
		return nil
	}
	s.summary.MeasuredTurns++
	if env.Usage.Availability != envelope.UsageReported {
		s.summary.InputOutput.unmeasured()
		s.summary.CacheRead.unmeasured()
		s.summary.CacheWrite.unmeasured()
		s.summary.Thinking.unmeasured()
		s.summary.Weighted.unmeasured()
		s.flag("token usage " + string(env.Usage.Availability))
		return nil
	}
	if s.summary.Pool == "copilot" {
		addQuantity(&s.summary.CacheRead, env.Usage.CacheRead)
		addQuantity(&s.summary.CacheWrite, env.Usage.CacheWrite)
		addQuantity(&s.summary.Thinking, env.Usage.Thinking)
		if env.Usage.Input == nil || env.Usage.Output == nil {
			s.summary.InputOutput.unmeasured()
		} else {
			s.summary.InputOutput.measured(*env.Usage.Input + *env.Usage.Output)
		}
		// Copilot publishes token diagnostics but no token weighting contract.
		s.summary.Weighted.unmeasured()
		return nil
	}

	observed := ""
	if env.Model.Observed != nil {
		observed = *env.Model.Observed
	}
	forceFallback := env.Model.Verification != envelope.Observed
	price, priceKey, fallback, err := book.priceFor(s.summary.Pool, observed, forceFallback)
	if err != nil {
		return err
	}
	if forceFallback {
		s.flag("model verification " + string(env.Model.Verification) + ": fallback " + priceKey)
	} else if fallback {
		s.flag("model " + observed + " missing pricebook: fallback " + priceKey)
	}
	if price.InputIncludesCache == CacheUnknown {
		s.flag("cache_read: unmeasured relation")
	}

	addQuantity(&s.summary.CacheRead, env.Usage.CacheRead)
	addQuantity(&s.summary.CacheWrite, env.Usage.CacheWrite)
	addQuantity(&s.summary.Thinking, env.Usage.Thinking)

	core, coreKnown := normalizedInputOutput(env.Usage, price.InputIncludesCache)
	if !coreKnown {
		s.summary.InputOutput.unmeasured()
		s.summary.Weighted.unmeasured()
		if !s.summary.BurnUnitsNA {
			s.summary.BurnUnits.unmeasured()
		}
		return nil
	}
	s.summary.InputOutput.measured(core)

	weighted := float64(core)
	if price.InputIncludesCache != CacheUnknown {
		var cacheKnown bool
		weighted, cacheKnown = addWeightedCache(weighted, env.Usage.CacheRead, price.CacheReadWeight)
		if cacheKnown {
			weighted, cacheKnown = addWeightedCache(weighted, env.Usage.CacheWrite, price.CacheWriteWeight)
		}
		if !cacheKnown {
			s.summary.Weighted.unmeasured()
			if !s.summary.BurnUnitsNA {
				s.summary.BurnUnits.unmeasured()
			}
			return nil
		}
	}
	s.summary.Weighted.measured(weighted)
	if !s.summary.BurnUnitsNA {
		if price.Multiplier == nil {
			s.summary.BurnUnits.unmeasured()
			s.flag("multiplier unavailable")
			return nil
		}
		s.summary.BurnUnits.measured(weighted * *price.Multiplier)
	}
	return nil
}

func (s *state) addProviderBilled(billed envelope.ProviderBilled) {
	if billed.Status == envelope.BilledStatusUnavailable {
		s.summary.AICreditsNano.unmeasured()
		s.summary.PremiumRequestCost.unmeasured()
		s.flag("provider billed usage unavailable")
		return
	}
	creditsMeasured := billed.Unit == envelope.BilledUnitAICredit
	if creditsMeasured {
		s.summary.AICreditsNano.measured(billed.NanoAmount)
	} else {
		s.summary.AICreditsNano.unmeasured()
	}
	premiumMeasured := billed.PremiumRequestCost != nil
	if !premiumMeasured {
		s.summary.PremiumRequestCost.unmeasured()
	} else {
		s.summary.PremiumRequestCost.measured(*billed.PremiumRequestCost)
	}
	if billed.Status == envelope.BilledStatusPartial {
		if creditsMeasured {
			s.summary.AICreditsNano.unmeasured()
		}
		if premiumMeasured {
			s.summary.PremiumRequestCost.unmeasured()
		}
		s.flag("provider billed usage partial")
	}
}

func addQuantity(quantity *Quantity, value *int64) {
	if value == nil {
		quantity.unmeasured()
		return
	}
	quantity.measured(*value)
}

func normalizedInputOutput(usage envelope.Usage, relation CacheRelation) (int64, bool) {
	if usage.Input == nil || usage.Output == nil {
		return 0, false
	}
	input := *usage.Input
	if relation == CacheIncluded {
		if usage.CacheRead == nil || *usage.CacheRead > input {
			return 0, false
		}
		input -= *usage.CacheRead
	}
	// Thinking is a provider-reported breakdown. It is intentionally not
	// added here, regardless of output_includes_thinking.
	return input + *usage.Output, true
}

func addWeightedCache(total float64, tokens *int64, weight *float64) (float64, bool) {
	if weight == nil {
		return total, true
	}
	if tokens == nil {
		return total, false
	}
	return total + float64(*tokens)*(*weight), true
}

var readLedgerEnvelope = fsutil.ReadFile

func readEnvelopes(root string, since *time.Time) ([]envelope.Envelope, error) {
	path := filepath.Join(root, "envelopes")
	if info, err := os.Stat(path); os.IsNotExist(err) {
		return make([]envelope.Envelope, 0), nil
	} else if err != nil {
		return nil, fmt.Errorf("ledger: stat envelopes %s: %w", path, err)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("ledger: envelopes root %s is not a directory", path)
	}
	var result []envelope.Envelope
	err := filepath.WalkDir(path, func(file string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || filepath.Ext(d.Name()) != ".json" {
			return nil
		}
		data, err := readLedgerEnvelope(file)
		if err != nil {
			return err
		}
		var env envelope.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			return fmt.Errorf("decode %s: %w", file, err)
		}
		if err := validateLedgerEnvelope(env); err != nil {
			return fmt.Errorf("decode %s: %w", file, err)
		}
		if since != nil {
			endedAt, err := time.Parse(time.RFC3339, env.EndedAt)
			if err != nil {
				return fmt.Errorf("decode ended_at in %s: %w", file, err)
			}
			if endedAt.Before(*since) {
				return nil
			}
		}
		result = append(result, env)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("ledger: walk envelopes %s: %w", path, err)
	}
	return result, nil
}

func validateLedgerEnvelope(env envelope.Envelope) error {
	if env.EnvelopeVersion == "" || env.EngagementID == "" || env.Seat == "" || env.Turn < 0 {
		return fmt.Errorf("ledger: invalid envelope identity")
	}
	switch env.Status {
	case envelope.StatusSuccess, envelope.StatusError, envelope.StatusRefused, envelope.StatusTimeout, envelope.StatusTruncated, envelope.StatusCancelled:
	default:
		return fmt.Errorf("ledger: invalid envelope status %q", env.Status)
	}
	switch env.Usage.Availability {
	case envelope.UsageReported, envelope.UsageUnreported, envelope.UsageCaptureFailed:
	default:
		return fmt.Errorf("ledger: invalid usage availability %q", env.Usage.Availability)
	}
	if err := env.Usage.ValidateBilling(); err != nil {
		return fmt.Errorf("ledger: invalid billing: %w", err)
	}
	for _, counter := range []*int64{env.Usage.Input, env.Usage.Output, env.Usage.CacheRead, env.Usage.CacheWrite, env.Usage.Thinking, env.Usage.ChargedMicros, env.Usage.ListEquivalentMicros} {
		if counter != nil && *counter < 0 {
			return fmt.Errorf("ledger: negative usage counter")
		}
	}
	return nil
}
