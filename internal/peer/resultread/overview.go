package resultread

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// MaxOverviewSlots is the maximum recorded panel shape a metadata overview
// will enumerate. Refusing a larger record is safer than silently truncating
// a requested slot and making its absence look like a completed plan.
const MaxOverviewSlots = 64
const MaxOverviewBytes = 64 << 10

// Overview records saved evidence without opening a response blob.
type Overview struct {
	Kind         string             `json:"kind"`
	EngagementID string             `json:"engagement_id"`
	Parent       OverviewParent     `json:"parent"`
	DelegationID string             `json:"delegation_id,omitempty"`
	Admission    *OverviewAdmission `json:"admission,omitempty"`
	Slots        []OverviewSlot     `json:"slots"`
	Counts       OverviewCounts     `json:"counts"`
	Wait         *OverviewWait      `json:"wait,omitempty"`
}

type OverviewParent struct {
	WinnerEngagementID *string `json:"winner_engagement_id,omitempty"`
	GateSource         *string `json:"gate_source,omitempty"`
	EngagementID       string  `json:"engagement_id"`
	ParentKind         string  `json:"parent_kind,omitempty"`
	State              string  `json:"state"`
	Verb               string  `json:"verb"`
}

type OverviewAdmission struct {
	PlanID       string `json:"plan_id"`
	Role         string `json:"role"`
	MemberIndex  *int   `json:"member_index,omitempty"`
	ChargedUnits int    `json:"charged_units"`
	GrantVersion int    `json:"grant_version"`
}

type OverviewSlot struct {
	Label              string             `json:"label,omitempty"`
	Synthesis          bool               `json:"synthesis,omitempty"`
	Seat               string             `json:"seat,omitempty"`
	RoleName           string             `json:"role_name,omitempty"`
	RequestedSlot      int                `json:"requested_slot"`
	EngagementID       string             `json:"engagement_id,omitempty"`
	Role               string             `json:"role,omitempty"`
	Admission          *OverviewAdmission `json:"admission,omitempty"`
	State              string             `json:"state"`
	ObservedState      string             `json:"observed_state,omitempty"`
	FailureReason      string             `json:"failure_reason,omitempty"`
	AvailableTurns     []int              `json:"available_turns"`
	Evidence           *OverviewEvidence  `json:"evidence,omitempty"`
	WorktreeCaptureSHA string             `json:"worktree_capture_sha,omitempty"`
	DiffEmpty          *bool              `json:"diff_empty,omitempty"`
}

// OverviewEvidence is recorded envelope testimony. It is intentionally not a
// retrieval locator: callers that need content must name a slot and read it.
type OverviewEvidence struct {
	Turn   int    `json:"turn"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type OverviewCounts struct {
	Requested int `json:"requested"`
	Admitted  int `json:"admitted"`
	Answered  int `json:"answered"`
}

type OverviewWait struct {
	Ended    string `json:"ended"`
	WaitedMS int64  `json:"waited_ms"`
}

// Keep each requested position even when a row is missing or unavailable.
func (r Reader) ReadOverview(id string) (*Overview, error) {
	parent, err := r.secureRow(id)
	if err != nil {
		return nil, err
	}
	ids, roles := parent.PlannedVoiceIDs()
	single := parent.ParentKind == "" && len(ids) == 0
	if single {
		ids = []string{id}
	}
	if len(ids) > MaxOverviewSlots {
		return nil, fmt.Errorf("metadata overview has %d requested slots; maximum is %d", len(ids), MaxOverviewSlots)
	}
	out := &Overview{
		Kind:         "metadata_overview",
		EngagementID: id,
		Parent:       OverviewParent{EngagementID: id, ParentKind: overviewParentKind(parent), State: string(parent.State), Verb: parent.Verb, WinnerEngagementID: parent.WinnerEngagementID, GateSource: parent.GateSource},
		DelegationID: parent.DelegationID,
		Admission:    overviewAdmission(parent),
		Slots:        make([]OverviewSlot, 0, len(ids)),
		Counts:       OverviewCounts{Requested: len(ids)},
	}
	for index, childID := range ids {
		slot := OverviewSlot{RequestedSlot: index, EngagementID: childID, Role: roles[childID], State: "missing", AvailableTurns: []int{}}
		child := parent
		if !single {
			child, err = r.secureOptionalRow(childID)
		}
		if err != nil {
			if os.IsNotExist(err) {
				out.Slots = append(out.Slots, slot)
				continue
			}
			slot.State = "unavailable"
			out.Slots = append(out.Slots, slot)
			continue
		}
		if child == nil {
			out.Slots = append(out.Slots, slot)
			continue
		}
		if !single && (child.ParentEngagementID == nil || *child.ParentEngagementID != id) {
			slot.State = "unavailable"
			out.Slots = append(out.Slots, slot)
			continue
		}
		out.Counts.Admitted++
		slot.State = string(child.State)
		slot.Seat = child.Seat
		if child.Role != nil {
			slot.RoleName = child.Role.Name
		}
		slot.Admission = overviewAdmission(child)
		if slot.Role == "" {
			slot.Role = child.AskPlanRole
		}
		turns, turnErr := r.secureTurns(childID)
		if turnErr != nil && !errors.Is(turnErr, os.ErrNotExist) {
			slot.State = "unavailable"
			out.Slots = append(out.Slots, slot)
			continue
		}
		if len(turns) == 0 {
			var refusal envelope.Envelope
			err := readRecord(r.EnvelopeRoot, filepath.Join(childID, "0.json"), &refusal)
			if err == nil && refusal.EngagementID == childID && refusal.Turn == 0 && refusal.Status == envelope.StatusRefused {
				slot.observe(&refusal)
			} else if !errors.Is(err, os.ErrNotExist) {
				slot.State = "unavailable"
			}
		} else {
			slot.AvailableTurns = turns
			turn := turns[len(turns)-1]
			var env envelope.Envelope
			if readRecord(r.EnvelopeRoot, filepath.Join(childID, strconv.Itoa(turn)+".json"), &env) != nil || env.EngagementID != childID || env.Turn != turn {
				slot.State = "unavailable"
				out.Slots = append(out.Slots, slot)
				continue
			}
			if slot.Seat == "" {
				slot.Seat = env.Seat
			}
			slot.observe(&env)
			slot.WorktreeCaptureSHA = env.WorktreeCaptureSHA
			slot.DiffEmpty = env.DiffEmpty
			if env.Response != nil {
				out.Counts.Answered++
				slot.Evidence = &OverviewEvidence{Turn: turn, SHA256: env.Response.SHA256, Bytes: env.Response.Bytes}
			}
		}
		out.Slots = append(out.Slots, slot)
	}
	return out, nil
}

func (s *OverviewSlot) observe(env *envelope.Envelope) {
	s.ObservedState = string(env.Status)
	if env.Error != nil && (s.State == string(registry.StateError) || s.State == string(registry.StateRetired)) {
		s.FailureReason = env.Error.Code
	}
}

// Marshal checks the whole document, including turn lists, before any output.
func (o *Overview) Marshal() ([]byte, error) {
	data, err := json.Marshal(o)
	if err == nil && len(data) > MaxOverviewBytes {
		return nil, fmt.Errorf("overview exceeds %d bytes, read one engagement instead", MaxOverviewBytes)
	}
	return data, err
}

func overviewParentKind(row *registry.Row) string {
	if row.ParentKind != "" {
		return row.ParentKind
	}
	if len(row.VoiceEngagementIDs) > 0 {
		return "hire"
	}
	return ""
}

func overviewAdmission(row *registry.Row) *OverviewAdmission {
	if row == nil || row.AskPlanGrant == nil {
		return nil
	}
	g := row.AskPlanGrant
	out := &OverviewAdmission{PlanID: g.PlanID, ChargedUnits: g.ChargedUnits, GrantVersion: g.GrantVersion}
	if row.AskPlanRole == "parent" && row.EngagementID == g.PlanID {
		out.Role = "parent"
		return out
	}
	for index, slot := range g.Slots {
		if slot.ID == row.EngagementID && slot.Role == row.AskPlanRole {
			out.Role = "child"
			out.MemberIndex = &index
			return out
		}
	}
	return nil
}
