package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func resultAskPlanGrant(parentID, childID string) admissionrecord.PlanGrant {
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
		CountAfter:    1,
		CountUnit:     admissionrecord.CountUnit,
		PoolScope:     admissionrecord.PoolScope,
		ChargedUnits:  1,
		Slots:         []admissionrecord.Slot{{ID: childID, Role: "ask_0"}},
	}
}

type resultAdmissionWire struct {
	PlanID       string `json:"plan_id"`
	Role         string `json:"role"`
	MemberIndex  *int   `json:"member_index"`
	ChargedUnits int    `json:"charged_units"`
	GrantVersion int    `json:"grant_version"`
}

type resultReceiptWire struct {
	Answerer string `json:"answerer"`
}

func resultJSONForRow(t *testing.T, row *registry.Row) map[string]json.RawMessage {
	t.Helper()
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	env := &envelope.Envelope{
		EngagementID: row.EngagementID,
		Seat:         row.Seat,
		Status:       envelope.StatusSuccess,
		Response:     &envelope.Response{SHA256: "test", Store: "test", BlobPath: "test", Bytes: 6},
	}
	if code := resultJSON(stdout, stderr, row.EngagementID, row, env, 1, []byte("answer"), true, nil, nil, false); code != exitOK {
		t.Fatalf("resultJSON exit = %d", code)
	}
	if err := stdout.Close(); err != nil {
		t.Fatalf("close result stdout: %v", err)
	}
	if err := stderr.Close(); err != nil {
		t.Fatalf("close result stderr: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readFile(t, stdout.Name())), &got); err != nil {
		t.Fatalf("result JSON: %v", err)
	}
	return got
}

func TestResultJSONAdmissionIsScopedToAskPlan(t *testing.T) {
	const parentID = "eng_result_parent"
	const childID = "eng_result_child"
	grant := resultAskPlanGrant(parentID, childID)
	child := statusTestRow(childID, registry.StateIdle)
	child.AskPlanGrant = &grant
	child.AskPlanRole = "ask_0"
	parent := parentID
	child.ParentEngagementID = &parent

	fanout := resultJSONForRow(t, child)
	raw, ok := fanout["admission"]
	if !ok {
		t.Fatalf("fan-out child result omitted admission: %v", fanout)
	}
	var admission resultAdmissionWire
	if err := json.Unmarshal(raw, &admission); err != nil {
		t.Fatalf("admission JSON: %v", err)
	}
	if admission.PlanID != parentID || admission.Role != "child" || admission.MemberIndex == nil || *admission.MemberIndex != 0 || admission.ChargedUnits != 1 || admission.GrantVersion != 2 {
		t.Fatalf("fan-out child admission = %+v", admission)
	}
	var receipt resultReceiptWire
	if err := json.Unmarshal(fanout["receipt"], &receipt); err != nil || receipt.Answerer != "OpenAI Codex; account: unknown; plan: unknown" {
		t.Fatalf("CLI result receipt = %+v, err=%v", receipt, err)
	}

	single := resultJSONForRow(t, statusTestRow("eng_single", registry.StateIdle))
	if _, ok := single["admission"]; ok {
		t.Fatalf("single ask result gained an empty admission key: %v", single)
	}
}
