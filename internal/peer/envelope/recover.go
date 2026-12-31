package envelope

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

// RecoverStaged publishes complete receipt files left by StoreIfAbsent after a
// process crash. It only accepts a staged file that decodes, validates, and
// names id, then uses StoreIfAbsent so an existing canonical receipt always
// wins. It leaves the staged evidence in place; recovery must make an existing
// provider result readable, never replace or delete it.
func RecoverStaged(root, id string) (int, error) {
	dir := filepath.Join(root, id)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("envelope: read staged receipts for %s: %w", id, err)
	}

	recovered := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), ".envelope-store-") {
			continue
		}
		data, err := fsutil.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var candidate Envelope
		if err := json.Unmarshal(data, &candidate); err != nil || candidate.EngagementID != id || candidate.Validate() != nil {
			// Preserve crash leftovers; never publish them as provider output.
			continue
		}
		_, _, stored, err := StoreIfAbsent(root, &candidate)
		if err != nil {
			return recovered, fmt.Errorf("envelope: publish staged receipt %s: %w", entry.Name(), err)
		}
		if stored {
			recovered++
		}
	}
	return recovered, nil
}

// ArtifactRecovery is the durable row evidence needed to make an assigned
// output artifact readable after its worker crashed before it could write an
// envelope. The recovered envelope is deliberately error-classified: bytes at
// the assigned path prove an artifact survived, not that the provider call
// completed successfully.
type ArtifactRecovery struct {
	EngagementID   string
	Turn           int
	Seat           string
	DriverTier     string
	ModelRequested string
	Fence          fence.Profile
	FenceBasis     fence.Basis
	Attachments    []Attachment
	Workdir        string
	BlobRoot       string
}

// RecoverAssignedArtifact publishes a nonempty <id>.result file only when its
// target turn has no canonical receipt. It preserves the original artifact,
// writes its bytes to the content-addressed store, and uses StoreIfAbsent so a
// concurrent normal harvest always wins.
func RecoverAssignedArtifact(root string, recovery ArtifactRecovery) (bool, error) {
	if recovery.EngagementID == "" || recovery.Workdir == "" {
		return false, nil
	}
	turns, err := Turns(root, recovery.EngagementID)
	if err != nil {
		return false, fmt.Errorf("envelope: inspect receipts for artifact recovery: %w", err)
	}
	for _, turn := range turns {
		if turn == recovery.Turn {
			return false, nil
		}
	}
	data, err := seatfile.Read(recovery.Workdir, recovery.EngagementID+".result")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("envelope: read assigned artifact: %w", err)
	}
	if len(data) == 0 {
		return false, nil
	}
	ref, err := blob.Write(recovery.BlobRoot, data)
	if err != nil {
		return false, fmt.Errorf("envelope: store recovered artifact: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	env := &Envelope{
		EnvelopeVersion: Version, EngagementID: recovery.EngagementID, Turn: recovery.Turn,
		Seat: recovery.Seat, DriverTier: recovery.DriverTier, Status: StatusError,
		Continuation: NoneContinuation(), Model: UnverifiedModel(recovery.ModelRequested), Usage: CaptureFailedUsage(),
		Fence: recovery.Fence, FenceBasis: recovery.FenceBasis, Attachments: recovery.Attachments,
		Response:  &Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
		Error:     &Error{Code: "stranded_invocation", Message: "recovered assigned output after a stranded invoking row; provider completion is not verified"},
		StartedAt: now, EndedAt: now,
	}
	_, _, stored, err := StoreIfAbsent(root, env)
	if err != nil {
		return false, fmt.Errorf("envelope: publish recovered artifact: %w", err)
	}
	return stored, nil
}
