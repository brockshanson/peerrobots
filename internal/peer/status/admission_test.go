package status

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func askPlanAdmissionGrant(parentID string, childIDs ...string) admissionrecord.PlanGrant {
	slots := make([]admissionrecord.Slot, 0, len(childIDs))
	for i, id := range childIDs {
		slots = append(slots, admissionrecord.Slot{ID: id, Role: "ask_" + strconv.Itoa(i)})
	}
	return admissionrecord.PlanGrant{
		RequestSHA256: strings.Repeat("a", 64),
		GrantVersion:  2,
		PlanID:        parentID,
		Kind:          admissionrecord.KindAskPlan,
		AdmittedAt:    "2026-01-01T00:00:00Z",
		Mode:          "enforced",
		Limit:         16,
		WindowSeconds: 60,
		CountBefore:   0,
		CountAfter:    len(slots),
		CountUnit:     admissionrecord.CountUnit,
		PoolScope:     admissionrecord.PoolScope,
		ChargedUnits:  len(slots),
		Slots:         slots,
	}
}

type admissionWire struct {
	PlanID       string `json:"plan_id"`
	Role         string `json:"role"`
	MemberIndex  *int   `json:"member_index"`
	ChargedUnits int    `json:"charged_units"`
	GrantVersion int    `json:"grant_version"`
}

func TestStatusJSONAdmissionForAskPlanParentAndChild(t *testing.T) {
	root := t.TempDir()
	const parentID = "eng_plan_parent"
	const childID = "eng_plan_child"
	grant := askPlanAdmissionGrant(parentID, childID)

	parent := baseRow(parentID, registry.StateInvoking)
	parent.FenceBasis = fence.BasisNoInvocation
	parent.ParentKind = "ask"
	parent.Voices = 1
	parent.VoiceEngagementIDs = []string{childID}
	parent.AskPlanGrant = &grant
	parent.AskPlanRole = "parent"
	writeRow(t, root, parent)

	child := baseRow(childID, registry.StateIdle)
	child.ParentEngagementID = strPtr(parentID)
	child.AskPlanGrant = &grant
	child.AskPlanRole = "ask_0"
	writeRow(t, root, child)

	report, err := Query(Options{
		RegistryRoot:    root,
		LeaseDir:        root,
		LogDir:          root + "/no-events",
		IncludeTerminal: true,
		Now:             func() time.Time { return time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	encoded, err := FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	var wire struct {
		Rows []struct {
			EngagementID string         `json:"engagement_id"`
			Admission    *admissionWire `json:"admission"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(encoded), &wire); err != nil {
		t.Fatalf("status JSON: %v\n%s", err, encoded)
	}
	if len(wire.Rows) != 2 {
		t.Fatalf("rows = %d, want parent and child: %s", len(wire.Rows), encoded)
	}
	got := map[string]*admissionWire{}
	for _, row := range wire.Rows {
		got[row.EngagementID] = row.Admission
	}
	parentAdmission := got[parentID]
	if parentAdmission == nil || parentAdmission.PlanID != parentID || parentAdmission.Role != "parent" || parentAdmission.MemberIndex != nil || parentAdmission.ChargedUnits != 1 || parentAdmission.GrantVersion != 2 {
		t.Fatalf("parent admission = %+v, want plan membership without a slot", parentAdmission)
	}
	childAdmission := got[childID]
	if childAdmission == nil || childAdmission.PlanID != parentID || childAdmission.Role != "child" || childAdmission.MemberIndex == nil || *childAdmission.MemberIndex != 0 || childAdmission.ChargedUnits != 1 || childAdmission.GrantVersion != 2 {
		t.Fatalf("child admission = %+v, want zero-based slot membership", childAdmission)
	}
	if strings.Contains(encoded, "request_sha256") || strings.Contains(encoded, `"slots"`) {
		t.Fatalf("status leaked raw grant material:\n%s", encoded)
	}
}
