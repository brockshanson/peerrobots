package main

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestResult_ParentRow_FollowsWinner(t *testing.T) {
	registryRoot, _, _ := resultFixture(t, "eng_winner", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "the winning answer\n"})

	winnerID := "eng_winner"
	parentRow := statusTestRow("eng_parent", registry.StateIdle)
	parentRow.Verb = "hire"
	parentRow.Fence = fence.DegenerateProfile()
	parentRow.FenceBasis = fence.BasisNoInvocation
	parentRow.Voices = 1
	parentRow.VoiceEngagementIDs = []string{winnerID}
	parentRow.WinnerEngagementID = &winnerID
	gateSource := "single-success"
	parentRow.GateSource = &gateSource
	if err := registry.Create(registryRoot, parentRow); err != nil {
		t.Fatalf("create parent row: %v", err)
	}

	code, stdout, stderr := resultRun(t, "eng_parent")
	if code != exitOK {
		t.Fatalf("expected exitOK, got %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "the winning answer") {
		t.Fatalf("expected stdout to carry the winner's bytes, got %q", stdout)
	}
	if !strings.Contains(stderr, "winner: eng_winner") {
		t.Fatalf("expected stderr to name the redirect, got %q", stderr)
	}
}

func TestResult_ParentRow_NoWinnerYet_PrintsInFlightHint(t *testing.T) {
	root := t.TempDir()
	registryRoot := root + "/registry"
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", root+"/envelopes")
	t.Setenv("PEER_BLOB_ROOT", root+"/blobs")

	parentRow := statusTestRow("eng_parent_running", registry.StateInvoking)
	parentRow.Verb = "hire"
	parentRow.Fence = fence.DegenerateProfile()
	parentRow.FenceBasis = fence.BasisNoInvocation
	parentRow.Voices = 2
	if err := registry.Create(registryRoot, parentRow); err != nil {
		t.Fatalf("create parent row: %v", err)
	}

	code, _, stderr := resultRun(t, "eng_parent_running")
	if code == exitOK {
		t.Fatalf("expected a non-OK exit for a parent with no winner yet, stderr=%s", stderr)
	}
	if !strings.Contains(stderr, "is still running") {
		t.Fatalf("expected the in-flight hint, got %q", stderr)
	}
}

func TestResultFailedHireLinksSavedReportWithoutPickingAWinner(t *testing.T) {
	const id = "eng_report"
	root, envRoot, _ := resultFixture(t, id, registry.StateError, fixtureTurn{turn: 1, status: envelope.StatusError, body: "answer survived"})
	env, err := envelope.ReadTurn(envRoot, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	env.Error.Code = "worktree_capture_failed"
	if _, _, err := envelope.Store(envRoot, env); err != nil {
		t.Fatal(err)
	}
	parent := statusTestRow("eng_parent", registry.StateError)
	parent.Verb, parent.Fence, parent.FenceBasis = "hire", fence.DegenerateProfile(), fence.BasisNoInvocation
	parent.Voices, parent.VoiceEngagementIDs = 2, []string{id, "eng_no_report"}
	if err := registry.Create(root, parent); err != nil {
		t.Fatal(err)
	}
	code, body, diag := resultRun(t, "eng_parent")
	if code != exitProviderFailed || body != "" || !strings.Contains(diag, "files weren't saved") || !strings.Contains(diag, "peer result "+id+" --turn 1") || strings.Contains(diag, "peer result eng_no_report") || strings.Contains(diag, "winner:") {
		t.Fatalf("failed parent exit %d: %q %s", code, body, diag)
	}
	code, body, diag = resultRun(t, id, "--turn", "1", "--ack")
	if code != exitProviderFailed || strings.TrimSpace(body) != "answer survived" || !strings.Contains(diag, "files weren't saved") || harvestedAt(t, root, id) == "" {
		t.Fatalf("ack erased failure or failed to mark reviewed report: exit %d: %q %s", code, body, diag)
	}
}
