package mcpserver

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func overviewFixtureWire(t *testing.T, parentID string, voices int) []byte {
	t.Helper()
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")

	ids := make([]string, voices)
	for i := 0; i < voices; i++ {
		ids[i] = parentID + "_v" + strconv.Itoa(i)
	}
	parent := &registry.Row{
		EngagementID: parentID, State: registry.StateIdle, Verb: "hire", DelegationID: "dlg_overview_fixture",
		VoiceEngagementIDs: ids, FenceBasis: fence.BasisNoInvocation, CreatedAt: "2026-12-12T00:00:00Z",
	}
	if err := registry.Create(registryRoot, parent); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		child := &registry.Row{
			EngagementID: id, State: registry.StateIdle, Verb: "hire", ParentEngagementID: &parentID,
			CreatedAt: "2026-12-12T00:00:00Z",
		}
		if err := registry.Create(registryRoot, child); err != nil {
			t.Fatal(err)
		}
		env := &envelope.Envelope{
			EnvelopeVersion: envelope.Version, EngagementID: id, Turn: 1, Seat: "codex", DriverTier: "cli", Status: envelope.StatusSuccess,
			Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("fixture"), Usage: envelope.UnreportedUsage(), FenceBasis: fence.BasisApplied,
			Response: &envelope.Response{SHA256: strings.Repeat("a", 64), Store: "test", BlobPath: "not-opened", Bytes: 128},
		}
		if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
			t.Fatal(err)
		}
	}

	reader := resultread.Reader{RegistryRoot: registryRoot, EnvelopeRoot: envelopeRoot}
	overview, err := reader.ReadOverview(parentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.Slots) != voices {
		t.Fatalf("overview fixture produced %d slots, want %d", len(overview.Slots), voices)
	}
	raw, err := json.Marshal(overview)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
