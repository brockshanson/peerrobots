package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestAskKillCLI_WireAndStatus(t *testing.T) {
	h := newAskTimeoutEnv(t)
	detachOut, startErr, startCode := h.run(t, "ask", "codex", "slow work", "--detach")
	if startCode != exitOK {
		t.Fatalf("start detached ask exit=%d stderr=%s", startCode, startErr)
	}
	id := strings.TrimSpace(detachOut)
	if id == "" {
		t.Fatalf("detached ask returned no engagement id: %q", detachOut)
	}
	waitForDetachedState(t, h.registryRoot, id, registry.StateInvoking)
	waitForLease(t, h.registryRoot, id)

	jsonOut, jsonErr, jsonCode := h.run(t, "ask", "kill", id, "--json")
	if jsonCode != exitOK {
		t.Fatalf("ask kill --json exit=%d stdout=%q stderr=%s", jsonCode, jsonOut, jsonErr)
	}
	var killed askKillOutput
	if err := json.Unmarshal([]byte(jsonOut), &killed); err != nil {
		t.Fatalf("ask kill --json is not JSON: %v %q", err, jsonOut)
	}
	if killed.Kind != "ask_kill" || killed.EngagementID != id || killed.Outcome != "cancelled" || !killed.Signaled {
		t.Fatalf("ask kill --json = %+v, want a signalled cancellation for %s", killed, id)
	}

	statusOut, statusErr, statusCode := h.run(t, "status", id, "--json")
	if statusCode != exitOK {
		t.Fatalf("status --json exit=%d stdout=%q stderr=%s", statusCode, statusOut, statusErr)
	}
	var after struct {
		Rows []struct {
			EngagementID string `json:"engagement_id"`
			State        string `json:"state"`
			RetireReason string `json:"retire_reason"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(statusOut), &after); err != nil || len(after.Rows) != 1 || after.Rows[0].EngagementID != id || after.Rows[0].State != string(registry.StateRetired) || after.Rows[0].RetireReason != "cancelled" {
		t.Fatalf("status --json after kill = %q, decoded=%+v err=%v", statusOut, after, err)
	}

	leadingJSON, leadingErr, leadingCode := h.run(t, "ask", "--json", "kill", id)
	if leadingCode != exitOK || leadingErr != "" {
		t.Fatalf("peer ask --json kill exit=%d stdout=%q stderr=%q", leadingCode, leadingJSON, leadingErr)
	}
	var leading askKillOutput
	if err := json.Unmarshal([]byte(leadingJSON), &leading); err != nil || leading.Kind != "ask_kill" || leading.Outcome != "nothing_to_kill" || leading.EngagementID != id {
		t.Fatalf("peer ask --json kill output=%q decoded=%+v err=%v", leadingJSON, leading, err)
	}

	humanOut, humanErr, humanCode := h.run(t, "ask", "kill", id)
	if humanCode != exitOK || humanOut != id+"\n" || !strings.Contains(humanErr, "had already ended") {
		t.Fatalf("idempotent human ask kill exit=%d stdout=%q stderr=%q", humanCode, humanOut, humanErr)
	}
}

func TestAskKillCLI_ExpiredLeaseReportsNotSignalled(t *testing.T) {
	h := newAskTimeoutEnv(t)
	detachOut, startErr, startCode := h.run(t, "ask", "codex", "slow work", "--detach")
	if startCode != exitOK {
		t.Fatalf("start detached ask exit=%d stderr=%s", startCode, startErr)
	}
	id := strings.TrimSpace(detachOut)
	// An expired lease leaves the worker running. Release and join it before
	// TempDir cleanup, or the still-running worker can race deletion while it
	// writes its terminal receipt.
	t.Cleanup(func() {
		_ = os.WriteFile(h.release, nil, 0o644)
		// Wait for the worker's done marker, not just idle: the worker still
		// removes its lease after the row goes idle.
		waitForDetachedTerminalState(t, h.registryRoot, id, registry.StateIdle, h.workerDoneDir)
	})
	waitForDetachedState(t, h.registryRoot, id, registry.StateInvoking)
	// The registry transition precedes the detached worker's lease write.
	// Poll the durable lease rather than assuming that observing `invoking`
	// also proves the worker has finished starting.
	lease := waitForLease(t, h.registryRoot, id)
	lease.LeaseExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	data, err := json.Marshal(lease)
	if err != nil {
		t.Fatalf("marshal expired lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(h.registryRoot, id+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write expired lease: %v", err)
	}

	out, stderr, code := h.run(t, "ask", "kill", id, "--json")
	if code != exitPartialKill {
		t.Fatalf("ask kill expired lease exit=%d stdout=%q stderr=%q, want partial kill", code, out, stderr)
	}
	var killed askKillOutput
	if err := json.Unmarshal([]byte(out), &killed); err != nil {
		t.Fatalf("ask kill expired lease JSON: %v %q", err, out)
	}
	if killed.Outcome != "not_signalled" || killed.Signaled || len(killed.Warnings) == 0 {
		t.Fatalf("ask kill expired lease JSON = %+v, want not_signalled with warning", killed)
	}
	row, err := registry.Load(h.registryRoot, id)
	if err != nil {
		t.Fatalf("load row after expired lease: %v", err)
	}
	if row.State != registry.StateInvoking {
		t.Fatalf("expired lease kill changed row state to %s, want invoking", row.State)
	}
}

func TestAskKillCLI_ConfirmStrandedWireAndHumanOutput(t *testing.T) {
	h := newAskTimeoutEnv(t)
	const id = "eng_confirm_stranded_cli"
	row := statusTestRow(id, registry.StateInvoking)
	row.Verb = "ask"
	if err := registry.Create(h.registryRoot, row); err != nil {
		t.Fatal(err)
	}

	jsonOut, jsonErr, jsonCode := h.run(t, "ask", "kill", id, "--confirm-stranded", "--json")
	if jsonCode != exitOK || jsonErr != "" {
		t.Fatalf("confirmed stranded JSON exit=%d stdout=%q stderr=%q", jsonCode, jsonOut, jsonErr)
	}
	var result askKillOutput
	if err := json.Unmarshal([]byte(jsonOut), &result); err != nil {
		t.Fatalf("confirmed stranded JSON is invalid: %v %q", err, jsonOut)
	}
	if result.Kind != "ask_kill" || result.Outcome != "stranded" || !result.ConfirmedStranded || result.Signaled {
		t.Fatalf("confirmed stranded JSON = %+v", result)
	}
	stored, err := registry.Load(h.registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != registry.StateError {
		t.Fatalf("confirmed stranded row state = %s, want error", stored.State)
	}

	humanOut, humanErr, humanCode := h.run(t, "ask", "kill", id, "--confirm-stranded")
	if humanCode != exitOK || humanOut != id+"\n" || !strings.Contains(humanErr, "had already ended") {
		t.Fatalf("confirmed stranded no-op exit=%d stdout=%q stderr=%q", humanCode, humanOut, humanErr)
	}
}

func TestAskKillCLI_ConfirmStrandedRecoversStagedAndAssignedArtifactAtConfiguredBlobRoot(t *testing.T) {
	h := newAskTimeoutEnv(t)
	blobRoot := filepath.Join(h.root, "configured-blobs")
	envelopeRoot := filepath.Join(h.root, "envelopes")
	env := h.env[:0:0]
	for _, kv := range h.env {
		if !strings.HasPrefix(kv, "PEERROBOTS_DIR=") && !strings.HasPrefix(kv, "PEER_BLOB_ROOT=") {
			env = append(env, kv)
		}
	}
	h.env = append(env, "PEER_BLOB_ROOT="+blobRoot)
	const id = "eng_confirm_stranded_cli_recovery"
	workdir := filepath.Join(h.root, "workdir")
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		t.Fatal(err)
	}
	row := statusTestRow(id, registry.StateInvoking)
	row.Workdir = &workdir
	row.Turns = 1
	row.ModelRequested = "test-model"
	row.Fence = fence.DegenerateProfile()
	row.FenceBasis = fence.BasisApplied
	if err := registry.Create(h.registryRoot, row); err != nil {
		t.Fatal(err)
	}

	stagedBody := []byte("staged first-turn response\n")
	stagedResponse, err := blob.Write(blobRoot, stagedBody)
	if err != nil {
		t.Fatalf("store staged response: %v", err)
	}
	staged := &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: id, Turn: 1,
		Seat: row.Seat, DriverTier: row.DriverTier, Status: envelope.StatusSuccess,
		Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel(row.ModelRequested),
		Usage: envelope.UnreportedUsage(), Fence: row.Fence, FenceBasis: row.FenceBasis,
		Response:  &envelope.Response{SHA256: stagedResponse.SHA256, Store: blob.StoreName, BlobPath: stagedResponse.Path, Bytes: stagedResponse.Bytes},
		StartedAt: time.Now().UTC().Format(time.RFC3339), EndedAt: time.Now().UTC().Format(time.RFC3339),
	}
	stagedJSON, err := json.Marshal(staged)
	if err != nil {
		t.Fatal(err)
	}
	stagedDir := filepath.Join(envelopeRoot, id)
	if err := os.MkdirAll(stagedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedDir, ".envelope-store-crashed"), stagedJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	assignedBody := []byte("assigned second-turn output\n")
	if err := os.WriteFile(filepath.Join(workdir, id+".result"), assignedBody, 0o644); err != nil {
		t.Fatal(err)
	}

	jsonOut, jsonErr, jsonCode := h.run(t, "ask", "kill", id, "--confirm-stranded", "--json")
	if jsonCode != exitOK || jsonErr != "" {
		t.Fatalf("confirmed stranded JSON exit=%d stdout=%q stderr=%q", jsonCode, jsonOut, jsonErr)
	}
	var result askKillOutput
	if err := json.Unmarshal([]byte(jsonOut), &result); err != nil {
		t.Fatalf("confirmed stranded JSON is invalid: %v %q", err, jsonOut)
	}
	if result.Kind != "ask_kill" || result.Outcome != "stranded" || !result.ConfirmedStranded || result.Signaled {
		t.Fatalf("confirmed stranded JSON = %+v", result)
	}
	stored, err := registry.Load(h.registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != registry.StateError {
		t.Fatalf("confirmed stranded row state = %s, want error", stored.State)
	}
	recoveredStaged, err := envelope.ReadTurn(envelopeRoot, id, 1)
	if err != nil {
		t.Fatalf("read recovered staged receipt: %v", err)
	}
	if recoveredStaged.Response == nil || recoveredStaged.Response.SHA256 != stagedResponse.SHA256 {
		t.Fatalf("recovered staged receipt = %+v, want %s", recoveredStaged.Response, stagedResponse.SHA256)
	}
	recoveredArtifact, err := envelope.ReadTurn(envelopeRoot, id, 2)
	if err != nil {
		t.Fatalf("read recovered assigned artifact receipt: %v", err)
	}
	if recoveredArtifact.Response == nil {
		t.Fatal("recovered assigned artifact has no response")
	}
	if rel, err := filepath.Rel(blobRoot, recoveredArtifact.Response.BlobPath); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		t.Fatalf("recovered artifact blob %s is outside the configured blob root %s", recoveredArtifact.Response.BlobPath, blobRoot)
	}
	if body, err := blob.ReadResponse(blobRoot, recoveredArtifact.Response.SHA256, recoveredArtifact.Response.BlobPath); err != nil || string(body) != string(assignedBody) {
		t.Fatalf("configured-root recovered artifact = %q err=%v, want %q", body, err, assignedBody)
	}
	resultOut, resultErr, resultCode := h.run(t, "result", id, "--raw")
	if resultCode != exitOK || resultErr == "" || resultOut != string(assignedBody) {
		t.Fatalf("peer result recovered artifact exit=%d stdout=%q stderr=%q", resultCode, resultOut, resultErr)
	}
}
