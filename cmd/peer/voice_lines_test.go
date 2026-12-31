package main

import (
	"io"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

func TestVoiceLabelsDoNotPromoteEarlierAnswers(t *testing.T) {
	view := &resultread.Overview{Parent: resultread.OverviewParent{Verb: "ask", State: "invoking"}, Slots: []resultread.OverviewSlot{
		{RequestedSlot: 0, Seat: "codex", RoleName: "analyst", Label: "@analyst", State: "invoking", ObservedState: "success", EngagementID: "eng_analyst"},
		{RequestedSlot: 1, Seat: "codex", RoleName: "checker", State: "idle", ObservedState: "success", EngagementID: "eng_checker"},
		{RequestedSlot: 2, Seat: "gemini", Synthesis: true, State: "missing", EngagementID: "eng_synthesis"},
	}}
	got := overviewVoices(io.Discard, view)
	for i, want := range []string{"Codex · @analyst · Running  eng_analyst", "Codex 2 · @checker · Answered  eng_checker", "Synthesis · Gemini · Waits for all  eng_synthesis"} {
		if got[i].text != want {
			t.Errorf("slot %d: got %q want %q", i, got[i].text, want)
		}
	}
	view.Parent.State = "error"
	view.Slots[0].State = "error"
	if rows := overviewVoices(io.Discard, view); !strings.Contains(rows[0].text, "Failed") || !strings.Contains(rows[2].text, "Not started") {
		t.Fatal(rows)
	}
}

func TestVoiceLabelsRespectThePlanAndCurrentTurn(t *testing.T) {
	s := &status.Snapshot{State: registry.StateInvoking, Panel: &status.Panel{Voices: []status.PanelVoice{
		{Seat: "codex", Label: "Reviewer", EngagementID: "eng_a", State: "invoking", Timing: &registry.TurnTiming{Turn: 2, StartedAt: "2026-12-26T00:00:00Z"}},
		{Seat: "codex", EngagementID: "eng_b", State: "invoking", LeaseState: "abandoned"},
		{Seat: "codex", EngagementID: "eng_c", State: "error", FailureReason: "sign_in_required"},
		{Seat: "codex", EngagementID: "eng_s", State: "error", Synthesis: true, Timing: &registry.TurnTiming{Turn: 1, StartedAt: "2026-12-26T00:00:00Z"}, FailureReason: "driver_contract_violation"},
		{Label: "Meeting\n notes", State: status.PanelVoiceSupplied},
	}}}
	rows := statusVoices(io.Discard, s)
	for i, want := range []string{"[0] Codex · Reviewer · No output yet  eng_a", "[1] Codex 2 · Lost contact  eng_b", "[2] Codex 3 · Sign-in failed  eng_c", "file Meeting notes · From a file", "[3] Synthesis · Codex · Failed  eng_s"} {
		if got := rows[i].label + " " + rows[i].text; got != want {
			t.Errorf("row %d: got %q want %q", i, got, want)
		}
	}
}
