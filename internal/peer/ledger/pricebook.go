// Package ledger aggregates captured peer envelopes into separate, non-fungible
// quota-pool views. It reads envelopes and registry rows only; it never writes
// usage back to either durable record.
package ledger

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

//go:embed pricebook.json
var embeddedPricebook []byte

// CacheRelation preserves the one relation that cannot safely be inferred
// from a token value alone. Its JSON form deliberately accepts booleans for
// established seats and the string "unknown" for the Gemini D8 gate.
type CacheRelation string

const (
	CacheIncluded CacheRelation = "included"
	CacheDisjoint CacheRelation = "disjoint"
	CacheUnknown  CacheRelation = "unknown"
)

func (r *CacheRelation) UnmarshalJSON(data []byte) error {
	var b bool
	if err := json.Unmarshal(data, &b); err == nil {
		if b {
			*r = CacheIncluded
		} else {
			*r = CacheDisjoint
		}
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("ledger: input_includes_cache must be true, false, or \"unknown\": %w", err)
	}
	if s != string(CacheUnknown) {
		return fmt.Errorf("ledger: input_includes_cache %q is invalid", s)
	}
	*r = CacheUnknown
	return nil
}

type ModelPrice struct {
	Multiplier             *float64      `json:"multiplier"`
	CacheReadWeight        *float64      `json:"cache_read_weight"`
	CacheWriteWeight       *float64      `json:"cache_write_weight"`
	InputIncludesCache     CacheRelation `json:"input_includes_cache"`
	OutputIncludesThinking bool          `json:"output_includes_thinking"`
	Aliases                []string      `json:"aliases"`
}

// Pricebook is keyed directly by pool, then by canonical model key. Keeping
// the JSON shape this flat makes the lookup relation visible to reviewers.
type Pricebook map[string]map[string]ModelPrice

// LoadPricebook uses the embedded table unless root/pricebook.json exists.
// The override is intentionally a normal project file: callers can keep it
// under version control even when runtime envelopes themselves are ignored.
func LoadPricebook(root string) (Pricebook, error) {
	data := embeddedPricebook
	path := filepath.Join(root, "pricebook.json")
	if override, err := os.ReadFile(path); err == nil {
		data = override
	} else if !os.IsNotExist(err) {
		return Pricebook{}, fmt.Errorf("ledger: read pricebook override %s: %w", path, err)
	}
	return DecodePricebook(data)
}

func DecodePricebook(data []byte) (Pricebook, error) {
	var book Pricebook
	if err := json.Unmarshal(data, &book); err != nil {
		return Pricebook{}, fmt.Errorf("ledger: decode pricebook: %w", err)
	}
	if len(book) == 0 {
		return Pricebook{}, fmt.Errorf("ledger: pricebook has no pools")
	}
	for pool, models := range book {
		if len(models) == 0 {
			return Pricebook{}, fmt.Errorf("ledger: pricebook pool %q has no models", pool)
		}
		for model, price := range models {
			if price.InputIncludesCache == "" {
				return Pricebook{}, fmt.Errorf("ledger: pricebook model %q in %q omits input_includes_cache", model, pool)
			}
			if price.InputIncludesCache == CacheUnknown && (price.CacheReadWeight != nil || price.CacheWriteWeight != nil) {
				return Pricebook{}, fmt.Errorf("ledger: pricebook model %q in %q applies cache weights despite an unknown relation", model, pool)
			}
		}
	}
	return book, nil
}

func (b Pricebook) priceFor(pool, observed string, forceFallback bool) (ModelPrice, string, bool, error) {
	entry, ok := b[pool]
	if !ok {
		return ModelPrice{}, "", false, fmt.Errorf("ledger: no pricebook pool for %q", pool)
	}
	if !forceFallback {
		if price, ok := entry[observed]; ok {
			return price, observed, false, nil
		}
		for key, price := range entry {
			for _, alias := range price.Aliases {
				if alias == observed {
					return price, key, false, nil
				}
			}
		}
	}

	keys := make([]string, 0, len(entry))
	for key := range entry {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	best := keys[0]
	for _, key := range keys[1:] {
		candidate, current := entry[key].Multiplier, entry[best].Multiplier
		if candidate != nil && (current == nil || *candidate > *current) {
			best = key
		}
	}
	return entry[best], best, true, nil
}
