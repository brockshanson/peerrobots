package status

import (
	"encoding/json"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"regexp"
	"strconv"
	"time"
)

// PlannedVoiceID is a bounded, validated ID, never an arbitrary string list.
type PlannedVoiceID struct{ ID string }

func (v PlannedVoiceID) MarshalJSON() ([]byte, error) { return json.Marshal(v.ID) }
func (v *PlannedVoiceID) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) != nil || !validHistoryID(s) {
		return errors.New("invalid planned voice ID")
	}
	v.ID = s
	return nil
}

// HireAdmission is original recorded history only. It has no current capacity,
// policy counters, execution paths, raw grant or invocation capability.
type HireAdmission struct {
	Source              string           `json:"source"`
	PlanID              string           `json:"plan_id"`
	AdmittedAt          string           `json:"admitted_at"`
	Mode                string           `json:"mode"`
	EnforcedAtAdmission bool             `json:"enforced_at_admission"`
	ChargedUnits        int              `json:"charged_units"`
	CountUnit           string           `json:"count_unit"`
	PoolScope           string           `json:"pool_scope"`
	PlannedVoiceIDs     []PlannedVoiceID `json:"planned_voice_ids"`
	JudgeSlotReserved   bool             `json:"judge_slot_reserved"`
}

var historyID = regexp.MustCompile(`^eng_[A-Za-z0-9_-]+$`)

func validHistoryID(s string) bool { return len(s) <= 160 && historyID.MatchString(s) }
func ValidateHireAdmission(a *HireAdmission) error {
	invalid := errors.New("invalid original hire admission")
	if a == nil {
		return invalid
	}
	if a.Source != "stored_original" && a.Source != "retained_sidecar" {
		return invalid
	}
	at, e := time.Parse(time.RFC3339, a.AdmittedAt)
	if e != nil || at.UTC().Truncate(time.Second).Format(time.RFC3339) != a.AdmittedAt {
		return invalid
	}
	n := len(a.PlannedVoiceIDs)
	units := n
	if n > 1 {
		units++
	}
	if !validHistoryID(a.PlanID) || n < 1 || n > 4 || a.ChargedUnits != units || a.JudgeSlotReserved != (n > 1) || a.CountUnit != admissionrecord.CountUnit || a.PoolScope != admissionrecord.PoolScope || (a.Mode != "off" && a.Mode != "enforced") || a.EnforcedAtAdmission != (a.Mode == "enforced") {
		return invalid
	}
	seen := map[string]bool{}
	for _, id := range a.PlannedVoiceIDs {
		if !validHistoryID(id.ID) || seen[id.ID] || (n > 1 && id.ID == a.PlanID) {
			return invalid
		}
		seen[id.ID] = true
	}
	if n == 1 && a.PlannedVoiceIDs[0].ID != a.PlanID {
		return invalid
	}
	return nil
}

// HireAdmissionFromGrant reuses the canonical structural validator and selects
// this one public allowlist. It performs no I/O, admission or authority check.
func HireAdmissionFromGrant(g admissionrecord.PlanGrant, source string) (*HireAdmission, error) {
	if admissionrecord.Validate(g) != nil {
		return nil, errors.New("invalid original hire admission")
	}
	a := &HireAdmission{Source: source, PlanID: g.PlanID, AdmittedAt: g.AdmittedAt, Mode: g.Mode, EnforcedAtAdmission: g.Mode == "enforced", ChargedUnits: g.ChargedUnits, CountUnit: g.CountUnit, PoolScope: g.PoolScope, PlannedVoiceIDs: []PlannedVoiceID{}}
	for _, slot := range g.Slots {
		if slot.Role == "judge" {
			a.JudgeSlotReserved = true
		} else {
			a.PlannedVoiceIDs = append(a.PlannedVoiceIDs, PlannedVoiceID{ID: slot.ID})
		}
	}
	if e := ValidateHireAdmission(a); e != nil {
		return nil, e
	}
	return a, nil
}
func HireAdmissionOf(row *registry.Row) (*HireAdmission, error) {
	original, ok := registry.MCPAdmissionOf(row)
	if !ok {
		return nil, nil
	}
	return HireAdmissionFromGrant(original.Grant, "stored_original")
}

// historyRow preserves the existing row loader. A dangling/unreadable entry is
// not silently treated as an absent member of a legitimate partial plan.
func historyRow(opts Options, id string) (*registry.Row, error) {
	row, e := opts.readRow(opts.RegistryRoot, id)
	if e == nil {
		return row, nil
	}
	if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	root, re := os.OpenRoot(opts.RegistryRoot)
	if re != nil {
		return nil, re
	}
	defer root.Close()
	if _, le := root.Lstat(id + ".json"); os.IsNotExist(le) {
		return nil, nil
	}
	return nil, errors.New("unavailable recorded hire family")
}
func hireAdmissionForRow(row *registry.Row, opts Options) (*HireAdmission, error) {
	a, ok := registry.MCPAdmissionOf(row)
	if !ok {
		return nil, nil
	}
	if row.ParentEngagementID != nil {
		parent, e := historyRow(opts, *row.ParentEngagementID)
		if e != nil {
			return nil, e
		}
		if parent != nil {
			if e = registry.ValidateMCPAdmissionFamily(parent, row); e != nil {
				return nil, e
			}
		}
	}
	if a.RowRole == "parent" {
		for _, id := range row.VoiceEngagementIDs {
			child, e := historyRow(opts, id)
			if e != nil {
				return nil, e
			}
			if child != nil {
				if e = registry.ValidateMCPAdmissionFamily(row, child); e != nil {
					return nil, e
				}
			}
		}
	}
	return HireAdmissionOf(row)
}

func admissionVersionFields(a *HireAdmission, put func(string, string)) {
	put("hire_admission_source", a.Source)
	put("hire_admission_plan_id", a.PlanID)
	put("hire_admission_at", a.AdmittedAt)
	put("hire_admission_mode", a.Mode)
	put("hire_admission_enforced", strconv.FormatBool(a.EnforcedAtAdmission))
	put("hire_admission_charged_units", strconv.Itoa(a.ChargedUnits))
	put("hire_admission_count_unit", a.CountUnit)
	put("hire_admission_pool_scope", a.PoolScope)
	put("hire_admission_planned_voices", strconv.Itoa(len(a.PlannedVoiceIDs)))
	for _, id := range a.PlannedVoiceIDs {
		put("hire_admission_voice_id", id.ID)
	}
	put("hire_admission_judge_reserved", strconv.FormatBool(a.JudgeSlotReserved))
}
