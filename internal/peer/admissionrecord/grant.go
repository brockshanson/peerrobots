// Package admissionrecord defines immutable original admission custody.
// A valid record is not an execution permit or a current quota decision.
package admissionrecord

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
)

const KindHire = "mcp_hire"
const KindAskPlan = "ask_plan"
const CountUnit = "admitted_planned_provider_start"
const PoolScope = "workspace_initial_starts"
const MaxGrantBytes = 8192

var ErrInvalid = errors.New("invalid immutable admission grant")
var identifier = regexp.MustCompile(`^eng_[A-Za-z0-9_-]+$`)

type Slot struct {
	ID   string `json:"id"`
	Role string `json:"role"`
}

type PlanGrant struct {
	RequestSHA256 string `json:"request_sha256,omitempty"`
	GrantVersion  int    `json:"grant_version"`
	PlanID        string `json:"plan_id"`
	Kind          string `json:"kind"`
	AdmittedAt    string `json:"admitted_at"`
	Mode          string `json:"mode"`
	Limit         int    `json:"limit"`
	WindowSeconds int    `json:"window_seconds"`
	CountBefore   int    `json:"count_before"`
	CountAfter    int    `json:"count_after"`
	CountUnit     string `json:"count_unit"`
	PoolScope     string `json:"pool_scope"`
	ChargedUnits  int    `json:"charged_units"`
	Slots         []Slot `json:"slots"`
}

func validID(s string) bool { return len(s) <= 160 && identifier.MatchString(s) }

// ValidateSlots checks only the fixed hire plan shape, never capacity or authority.
func ValidateSlots(planID string, slots []Slot) error {
	if !validID(planID) {
		return ErrInvalid
	}
	n := len(slots)
	voices := n
	if n > 1 {
		voices = n - 1
	}
	if voices < 1 || voices > 4 || (voices == 1 && n != 1) {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for i, s := range slots {
		expected := "judge"
		if i < voices {
			expected = "voice_" + string(rune('0'+i))
		}
		if s.Role != expected || !validID(s.ID) || seen[s.ID] {
			return ErrInvalid
		}
		seen[s.ID] = true
	}
	if n == 1 {
		if planID != slots[0].ID {
			return ErrInvalid
		}
	} else if seen[planID] {
		return ErrInvalid
	}
	return nil
}

func Validate(g PlanGrant) error {
	if g.CountUnit != CountUnit || g.PoolScope != PoolScope || g.ChargedUnits != len(g.Slots) || validateGrantShape(g) != nil {
		return ErrInvalid
	}
	if g.Mode != "enforced" && g.Mode != "off" {
		return ErrInvalid
	}
	if g.Limit < 1 || g.Limit > 100000 || g.WindowSeconds < 1 || g.WindowSeconds > 604800 || g.CountBefore < 0 || g.CountBefore > 200000 || g.CountAfter != g.CountBefore+g.ChargedUnits || g.CountAfter > 200016 {
		return ErrInvalid
	}
	if g.Mode == "enforced" && g.CountAfter > g.Limit {
		return ErrInvalid
	}
	at, err := time.Parse(time.RFC3339, g.AdmittedAt)
	if err != nil || at.IsZero() || at.UTC().Truncate(time.Second).Format(time.RFC3339) != g.AdmittedAt {
		return ErrInvalid
	}
	return nil
}

// Decode rejects ambiguous/unknown/missing JSON fields before semantic validation.
func Decode(data []byte) (PlanGrant, error) {
	var g PlanGrant
	if len(data) > MaxGrantBytes || strictValue(data) != nil {
		return g, ErrInvalid
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || (len(fields) != 13 && len(fields) != 14) {
		return g, ErrInvalid
	}
	required := []string{"grant_version", "plan_id", "kind", "admitted_at", "mode", "limit", "window_seconds", "count_before", "count_after", "count_unit", "pool_scope", "charged_units", "slots"}
	for _, key := range required {
		if _, ok := fields[key]; !ok {
			return g, ErrInvalid
		}
	}
	if len(fields) == 14 && fields["request_sha256"] == nil {
		return g, ErrInvalid
	}
	var slots []map[string]json.RawMessage
	if json.Unmarshal(fields["slots"], &slots) != nil {
		return g, ErrInvalid
	}
	for _, slot := range slots {
		if len(slot) != 2 || slot["id"] == nil || slot["role"] == nil {
			return g, ErrInvalid
		}
	}
	for _, v := range fields {
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return g, ErrInvalid
		}
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&g) != nil || Validate(g) != nil || (g.Kind == KindHire && len(fields) != 13) || (g.Kind == KindAskPlan && len(fields) != 14) {
		return PlanGrant{}, ErrInvalid
	}
	return g, nil
}

func strictValue(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 8 {
			return ErrInvalid
		}
		t, err := d.Token()
		if err != nil {
			return ErrInvalid
		}
		if delim, ok := t.(json.Delim); ok {
			switch delim {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					k, e := d.Token()
					if e != nil {
						return ErrInvalid
					}
					s, ok := k.(string)
					if !ok || seen[s] {
						return ErrInvalid
					}
					seen[s] = true
					if walk(depth+1) != nil {
						return ErrInvalid
					}
				}
				end, e := d.Token()
				if e != nil || end != json.Delim('}') {
					return ErrInvalid
				}
			case '[':
				for d.More() {
					if walk(depth+1) != nil {
						return ErrInvalid
					}
				}
				end, e := d.Token()
				if e != nil || end != json.Delim(']') {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
		}
		return nil
	}
	if walk(0) != nil {
		return ErrInvalid
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrInvalid
	}
	return nil
}

// Ask plans have a separate versioned shape; the hire v1 contract remains closed.
func ValidateAskSlots(parent string, slots []Slot) error {
	if !validID(parent) || len(slots) < 1 || len(slots) > 16 {
		return ErrInvalid
	}
	seen := map[string]bool{parent: true}
	for i, s := range slots {
		if !validID(s.ID) || seen[s.ID] || s.Role != "ask_"+strconv.Itoa(i) {
			return ErrInvalid
		}
		seen[s.ID] = true
	}
	return nil
}
func validateGrantShape(g PlanGrant) error {
	if g.Kind == KindHire {
		if g.GrantVersion != 1 || g.RequestSHA256 != "" {
			return ErrInvalid
		}
		return ValidateSlots(g.PlanID, g.Slots)
	}
	if g.Kind != KindAskPlan || g.GrantVersion != 2 || !hashutil.ValidSHA256Hex(g.RequestSHA256) {
		return ErrInvalid
	}
	return ValidateAskSlots(g.PlanID, g.Slots)
}
