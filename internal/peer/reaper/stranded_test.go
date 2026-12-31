package reaper_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestSweepStrandedInvocations_TerminalizesOnlyProvenDeadLeaf(t *testing.T) {
	checkStrandedLeaf(t, nil)
}

func TestReapingKeepsOnlyObservedProviderTimes(t *testing.T) {
	checkStrandedLeaf(t, &registry.TurnTiming{Turn: 1, StartedAt: "2026-12-13T00:00:00.000Z", FirstOutputAt: "2026-12-13T00:00:01.000Z"})
}

func checkStrandedLeaf(t *testing.T, timing *registry.TurnTiming) {
	t.Helper()
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	blobRoot := filepath.Join(root, "blobs")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	dead := &registry.Row{EngagementID: "eng_stranded_dead", Seat: "codex", State: registry.StateInvoking, Timing: timing}
	unknown := &registry.Row{EngagementID: "eng_stranded_unknown", Seat: "codex", State: registry.StateInvoking}
	if err := registry.Create(registryRoot, dead); err != nil {
		t.Fatal(err)
	}
	if err := registry.Create(registryRoot, unknown); err != nil {
		t.Fatal(err)
	}
	writeReapTestLease(t, registryRoot, dead.EngagementID, host, 999999, time.Now().Add(-time.Hour))
	response, err := blob.Write(blobRoot, []byte("durable staged response"))
	if err != nil {
		t.Fatal(err)
	}
	staged := &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: dead.EngagementID, Turn: 1, Seat: "codex", DriverTier: "process",
		Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("test"),
		Usage: envelope.UnreportedUsage(), Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied,
		Response:  &envelope.Response{SHA256: response.SHA256, Store: blob.StoreName, BlobPath: response.Path, Bytes: response.Bytes},
		StartedAt: "2026-12-13T00:00:00Z", EndedAt: "2026-12-13T00:00:01Z",
	}
	stagedJSON, err := json.Marshal(staged)
	if err != nil {
		t.Fatal(err)
	}
	stagedDir := filepath.Join(envelopeRoot, dead.EngagementID)
	if err := os.MkdirAll(stagedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedDir, ".envelope-store-crashed"), stagedJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := reaper.SweepStrandedInvocations(reaper.StrandedInvocationSweepOptions{
		RegistryRoot: registryRoot,
		LeaseDir:     registryRoot,
		EnvelopeRoot: envelopeRoot,
		Host:         host,
		Probe:        func(int) bool { return false },
		Now:          time.Now,
		Stderr:       os.Stderr,
	})
	if err != nil {
		t.Fatalf("SweepStrandedInvocations: %v", err)
	}
	if result.Visited != 2 || len(result.Terminalized) != 1 || result.Terminalized[0].EngagementID != dead.EngagementID {
		t.Fatalf("sweep result = %+v, want only %s terminalized", result, dead.EngagementID)
	}
	if got := result.Terminalized[0].Reason; !strings.Contains(got, "stranded invoking") {
		t.Fatalf("terminalization reason = %q, want stranding named", got)
	}
	for id, want := range map[string]registry.State{dead.EngagementID: registry.StateError, unknown.EngagementID: registry.StateInvoking} {
		row, err := registry.Load(registryRoot, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.State != want {
			t.Fatalf("row %s state = %s, want %s", id, row.State, want)
		}
	}
	reaped, err := registry.Load(registryRoot, dead.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reaped.Timing, timing) {
		t.Fatalf("reaped timing = %+v, want unchanged observations %+v", reaped.Timing, timing)
	}
	stored, err := envelope.ReadTurn(envelopeRoot, dead.EngagementID, 1)
	if err != nil {
		t.Fatalf("staged receipt was not published: %v", err)
	}
	if stored.Response == nil || stored.Response.SHA256 != response.SHA256 {
		t.Fatalf("published staged receipt = %+v, want durable response %s", stored.Response, response.SHA256)
	}
}

func TestSweepStrandedInvocations_RecoversAssignedArtifactToConfiguredBlobRoot(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	blobRoot := filepath.Join(root, "configured-blobs")
	workdir := filepath.Join(root, "workdir")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		t.Fatal(err)
	}

	row := &registry.Row{EngagementID: "eng_stranded_artifact", Seat: "codex", State: registry.StateInvoking, Workdir: &workdir}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	writeReapTestLease(t, registryRoot, row.EngagementID, host, 999999, time.Now().Add(-time.Hour))
	artifact := []byte("assigned output left by a stranded worker\n")
	if err := os.WriteFile(filepath.Join(workdir, row.EngagementID+".result"), artifact, 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := reaper.SweepStrandedInvocations(reaper.StrandedInvocationSweepOptions{
		RegistryRoot: registryRoot,
		LeaseDir:     registryRoot,
		EnvelopeRoot: envelopeRoot,
		BlobRoot:     blobRoot,
		Host:         host,
		Probe:        func(int) bool { return false },
		Now:          time.Now,
		Stderr:       os.Stderr,
	})
	if err != nil {
		t.Fatalf("SweepStrandedInvocations: %v", err)
	}
	if len(result.Terminalized) != 1 || result.Terminalized[0].EngagementID != row.EngagementID {
		t.Fatalf("sweep result = %+v, want %s terminalized", result, row.EngagementID)
	}
	recovered, err := envelope.ReadTurn(envelopeRoot, row.EngagementID, 1)
	if err != nil {
		t.Fatalf("read recovered assigned artifact receipt: %v", err)
	}
	if recovered.Response == nil {
		t.Fatal("recovered assigned artifact has no response")
	}
	body, err := blob.ReadResponse(blobRoot, recovered.Response.SHA256, recovered.Response.BlobPath)
	if err != nil {
		t.Fatalf("read recovered artifact from configured blob root: %v", err)
	}
	if string(body) != string(artifact) {
		t.Fatalf("recovered body = %q, want %q", body, artifact)
	}
}

func TestSweepStrandedInvocations_DoesNotTerminalizeNudgedInvocation(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	workdir := filepath.Join(root, "workdir")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	row := &registry.Row{EngagementID: "eng_stranded_nudged", Seat: "codex", State: registry.StateInvoking, Workdir: &workdir}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	writeReapTestLease(t, registryRoot, row.EngagementID, host, 999999, time.Now().Add(-time.Hour))

	interleaved := false
	result, err := reaper.SweepStrandedInvocations(reaper.StrandedInvocationSweepOptions{
		RegistryRoot: registryRoot,
		LeaseDir:     registryRoot,
		EnvelopeRoot: filepath.Join(root, "envelopes"),
		Host:         host,
		Probe: func(int) bool {
			if interleaved {
				return false
			}
			interleaved = true
			if _, err := registry.Update(registryRoot, row.EngagementID, func(current *registry.Row) error {
				current.State = registry.StateIdle
				current.Turns++
				return nil
			}); err != nil {
				t.Fatalf("finish first turn: %v", err)
			}
			if _, err := registry.Update(registryRoot, row.EngagementID, func(current *registry.Row) error {
				current.State = registry.StateInvoking
				return nil
			}); err != nil {
				t.Fatalf("nudge next turn: %v", err)
			}
			writeReapTestLease(t, registryRoot, row.EngagementID, host, 999998, time.Now().Add(time.Hour))
			return false
		},
		Now:    time.Now,
		Stderr: os.Stderr,
	})
	if err != nil {
		t.Fatalf("SweepStrandedInvocations: %v", err)
	}
	if !interleaved || len(result.Terminalized) != 0 {
		t.Fatalf("sweep result = %+v, want the nudged invocation preserved", result)
	}
	current, err := registry.Load(registryRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != registry.StateInvoking || current.Turns != 1 {
		t.Fatalf("nudged row = state=%s turns=%d, want invoking turn 1", current.State, current.Turns)
	}
}

func TestSweepStrandedInvocations_RechecksLeaseUnderRegistryLock(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	row := &registry.Row{EngagementID: "eng_stranded_renewed", Seat: "codex", State: registry.StateInvoking}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	writeReapTestLease(t, registryRoot, row.EngagementID, host, 999999, time.Now().Add(-time.Hour))

	renewed := false
	result, err := reaper.SweepStrandedInvocations(reaper.StrandedInvocationSweepOptions{
		RegistryRoot: registryRoot,
		LeaseDir:     registryRoot,
		EnvelopeRoot: filepath.Join(root, "envelopes"),
		Host:         host,
		Probe: func(int) bool {
			if !renewed {
				renewed = true
				writeReapTestLease(t, registryRoot, row.EngagementID, host, 999998, time.Now().Add(time.Hour))
			}
			return false
		},
		Now:    time.Now,
		Stderr: os.Stderr,
	})
	if err != nil {
		t.Fatalf("SweepStrandedInvocations: %v", err)
	}
	if !renewed || len(result.Terminalized) != 0 {
		t.Fatalf("sweep result = %+v, want the renewed invocation preserved", result)
	}
	current, err := registry.Load(registryRoot, row.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != registry.StateInvoking {
		t.Fatalf("renewed row state = %s, want invoking", current.State)
	}
}

func TestSweepStrandedInvocations_ReportsTerminalizationUpdateErrors(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	row := &registry.Row{EngagementID: "eng_stranded_update_error", Seat: "codex", State: registry.StateInvoking}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	writeReapTestLease(t, registryRoot, row.EngagementID, host, 999999, time.Now().Add(-time.Hour))

	result, err := reaper.SweepStrandedInvocations(reaper.StrandedInvocationSweepOptions{
		RegistryRoot: registryRoot,
		LeaseDir:     registryRoot,
		EnvelopeRoot: filepath.Join(root, "envelopes"),
		Host:         host,
		Probe: func(int) bool {
			if err := os.Remove(filepath.Join(registryRoot, row.EngagementID+".json")); err != nil {
				t.Fatalf("remove row before terminal update: %v", err)
			}
			return false
		},
		Now:    time.Now,
		Stderr: os.Stderr,
	})
	if err != nil {
		t.Fatalf("SweepStrandedInvocations: %v", err)
	}
	if len(result.Errors) != 1 || result.Errors[0].EngagementID != row.EngagementID || !strings.Contains(result.Errors[0].Err, "terminalize:") {
		t.Fatalf("sweep errors = %+v, want terminalization update error for %s", result.Errors, row.EngagementID)
	}
}
