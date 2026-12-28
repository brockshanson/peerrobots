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
