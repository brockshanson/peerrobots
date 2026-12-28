package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func writeEnvelopeFixture(t *testing.T, root, id string, turn int, env envelope.Envelope) {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, itoaTest(turn)+".json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestBuildHireOutcome_NonHireVerb_Nil(t *testing.T) {
	row := baseRow("eng_oc1", registry.StateIdle)
	row.Verb = "ask"
	workdir := "/tmp/whatever"
	row.Workdir = &workdir
	if got := buildHireOutcome(row, Options{}); got != nil {
		t.Fatalf("got %+v, want nil for a non-hire verb", got)
	}
}

func TestBuildHireOutcome_NotIdle_Nil(t *testing.T) {
	row := baseRow("eng_oc2", registry.StateInvoking)
	row.Verb = "hire"
	workdir := "/tmp/whatever"
	row.Workdir = &workdir
	if got := buildHireOutcome(row, Options{}); got != nil {
		t.Fatalf("got %+v, want nil for a non-idle row", got)
	}
}

func TestBuildHireOutcome_NoWorkdir_Nil(t *testing.T) {
	row := baseRow("eng_oc3", registry.StateIdle)
	row.Verb = "hire"
	if got := buildHireOutcome(row, Options{}); got != nil {
		t.Fatalf("got %+v, want nil when the row has no workdir", got)
	}
}

func TestBuildHireOutcome_NoEnvelope_Nil(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_oc4", registry.StateIdle)
	row.Verb = "hire"
	workdir := "/tmp/whatever"
	row.Workdir = &workdir
	if got := buildHireOutcome(row, Options{EnvelopeRoot: dir}); got != nil {
		t.Fatalf("got %+v, want nil when no envelope was ever written", got)
	}
}

func TestBuildHireOutcome_PopulatesFromRealEnvelope(t *testing.T) {
	dir := t.TempDir()
	row := baseRow("eng_oc5", registry.StateIdle)
	row.Verb = "hire"
	workdir := filepath.Join(dir, "worktree")
	row.Workdir = &workdir

	observedModel := "gpt-5.6-terra"
	diffEmpty := false
	input, output := int64(100), int64(20)
	env := envelope.Envelope{
		Status:             envelope.StatusSuccess,
		Model:              envelope.Model{Requested: "gpt-5.6-terra", Observed: &observedModel, Verification: envelope.Observed, Source: strPtr("rollout_turn_context")},
		Usage:              envelope.Usage{Availability: envelope.UsageReported, Input: &input, Output: &output},
		WorktreeCaptureSHA: "5cddeb61051d0c93d851ef8333ab24d14483bd83",
		DiffEmpty:          &diffEmpty,
	}
	writeEnvelopeFixture(t, dir, row.EngagementID, 1, env)

	got := buildHireOutcome(row, Options{EnvelopeRoot: dir})
	if got == nil {
		t.Fatal("got nil, want a populated Outcome")
	}
	if got.CaptureSHA != env.WorktreeCaptureSHA {
		t.Fatalf("CaptureSHA = %q, want %q", got.CaptureSHA, env.WorktreeCaptureSHA)
	}
	if got.ArtifactPath != filepath.Join(workdir, row.EngagementID+".result") {
		t.Fatalf("ArtifactPath = %q, want the deterministic formula", got.ArtifactPath)
	}
	if !got.DiffEmptyKnown || got.DiffEmpty != false {
		t.Fatalf("DiffEmpty = %v (known=%v), want false/true", got.DiffEmpty, got.DiffEmptyKnown)
	}
	if got.ModelObserved != observedModel {
		t.Fatalf("ModelObserved = %q, want %q", got.ModelObserved, observedModel)
	}
	if got.Usage == nil || got.Usage.Input == nil || *got.Usage.Input != input {
		t.Fatalf("Usage = %+v, want Input=%d", got.Usage, input)
	}
}
