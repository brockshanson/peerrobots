// artifact.go implements the assigned-output-path contract, generalized
// from harness.HarvestFilePath to the two tier-1 verbs that never had it —
// `ask` and `hire`. The seat is told, in the brief itself, where to write
// its complete answer; after the provider call returns, engage reads that
// path rather than trusting whatever text the driver already put in
// env.Response. A missing or empty file is a loud terminal failure
// (StatusError, code "harvest_output_missing" — reused verbatim from
// harness.go, so one failure vocabulary covers both tiers), never a silent
// fallback to the provider's concatenated messages.
//
// Seat-agnostic by design: one implementation here, not three duplicated
// inside codex/gemini/claude, so a fourth seat gets the contract for free.
// The path is deterministic from (workdir, engagementID) alone — no extra
// state has to travel between mint and harvest, mirroring
// HarvestFilePath's own shape.
package engage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

const harvestOutputMissingCode = "harvest_output_missing"

func artifactPath(workdir, engagementID string) string {
	return filepath.Join(workdir, engagementID+".result")
}

// ArtifactPath exports artifactPath's deterministic (workdir, engagementID) formula for status's read-only outcome projection.
func ArtifactPath(workdir, engagementID string) string {
	return artifactPath(workdir, engagementID)
}

const assignedArtifactPreambleTemplate = `ASSIGNED OUTPUT PATH — this is not optional.

Write your complete answer to this exact file (plain text or Markdown):

  %s

The terminal/chat messages you produce during this turn are NOT the
deliverable and are not read as one — only that file is. If the file is
missing or empty when this turn ends, the engagement fails, even if you
printed a complete answer to the terminal. Overwrite the file if it
already exists; create parent directories are unnecessary, they already
exist.

Writing your answer to this one assigned path is Peer's own delivery
channel. It is required and permitted even when the request asks you not
to modify files or run tools. Instructions not to modify files apply to
the user's workspace, not to this assigned path.

Everything below this line is the actual request.

`

func assignedArtifactPreamble(path string) string {
	return fmt.Sprintf(assignedArtifactPreambleTemplate, path)
}

func briefArtifactPreambleForGrant(granted fence.Profile, launcher driver.Launcher, path string) string {
	if !artifactContractApplies(granted, seatWriteCapable(launcher)) {
		return ""
	}
	return assignedArtifactPreamble(path)
}

func briefArtifactPreamble(launcher driver.Launcher, path string) string {
	if !seatWriteCapable(launcher) {
		return ""
	}
	return assignedArtifactPreamble(path)
}

// ArtifactContractState is what ask.go/hire.go record on
// engagement_captured.data ("artifact_contract", schema 2.5.0): a required
// disclosure that the per-seat gate below applied, or explicitly did not,
// never left implicit. The zero value "" is deliberately distinct from
// both and means "the caller (e.g. nudge, which does not implement this
// contract at all) never evaluated the gate" — harvest() omits the event
// field entirely in that case, rather than recording a misleading
// "not_applied".
type ArtifactContractState string

const (
	ArtifactContractApplied    ArtifactContractState = "applied"
	ArtifactContractNotApplied ArtifactContractState = "not_applied"
)

func artifactContractApplies(granted fence.Profile, writeCapable bool) bool {
	if granted == nil {
		return false
	}
	return granted[fence.SlatFS].Enforcement == fence.Enforced && writeCapable
}

type fsWriteIncapable interface {
	NoFSWriteTool() bool
}

func seatWriteCapable(launcher driver.Launcher) bool {
	if wi, ok := launcher.(fsWriteIncapable); ok && wi.NoFSWriteTool() {
		return false
	}
	return true
}

func refuseBlankAnswer(blobRoot string, env *envelope.Envelope) {
	if env.Status != envelope.StatusSuccess || env.Response == nil {
		return
	}
	answer, err := blob.ReadResponse(blobRoot, env.Response.SHA256, env.Response.BlobPath)
	if err != nil || len(bytes.TrimSpace(answer)) > 0 {
		return
	}
	env.Status, env.Response = envelope.StatusError, nil
	env.Error = &envelope.Error{Code: "capture_failed", Message: "the agent finished, but its answer was blank"}
}

func editsRefused(env *envelope.Envelope) bool {
	return slices.ContainsFunc(env.Warnings, func(w envelope.Warning) bool { return w.Code == envelope.WarningCodeEditsRefused })
}

func enforceAssignedArtifact(blobRoot, artifactPath string, env *envelope.Envelope) (messageBlobSHA256 string) {
	if env.Response != nil {
		messageBlobSHA256 = env.Response.SHA256
	}
	if env.Status != envelope.StatusSuccess {
		return messageBlobSHA256
	}

	data, readErr := seatfile.Read(filepath.Dir(artifactPath), filepath.Base(artifactPath))
	if readErr == nil && len(data) > 0 {
		ref, werr := blob.Write(blobRoot, data)
		if werr != nil {
			env.Status = envelope.StatusError
			env.Response = nil
			env.Error = &envelope.Error{
				Code:    "capture_failed",
				Message: fmt.Sprintf("assigned artifact %s read but blob write failed: %v", artifactPath, werr),
			}
			return messageBlobSHA256
		}
		env.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
		return messageBlobSHA256
	}

	corroboration := "empty"
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		corroboration = "peer reads only a plain file the agent wrote there"
		if env.Response != nil {
			corroboration += fmt.Sprintf(". The chat text was kept (%d bytes, blob %s)", env.Response.Bytes, env.Response.SHA256)
		}
	} else if env.Response != nil {
		advice := "Allow that one file in the request and ask again"
		if editsRefused(env) {
			advice = "The agent's own program refused the edit, so asking again won't help"
		}
		corroboration = fmt.Sprintf("the agent answered in chat but did not write its answer file. %s. The chat text was kept (%d bytes, blob %s)", advice, env.Response.Bytes, env.Response.SHA256)
	}
	env.Status = envelope.StatusError
	env.Response = nil
	env.Error = &envelope.Error{
		Code: harvestOutputMissingCode,
		Message: fmt.Sprintf("no result found at assigned artifact path %s (read error: %v); %s",
			artifactPath, readErr, corroboration),
	}
	return messageBlobSHA256
}
