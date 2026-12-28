//go:build darwin || linux

package harness

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestHarvestOnSubagentStop_UpdatePreservesConcurrentRowFields(t *testing.T) {
	opts := testRoots(t)
	withAgentDef(t, opts.AgentsDir, "lean-worker", "name: lean-worker\ntools: Read, Grep, Glob")
	minted := mintOne(t, opts, "sess-harvest-update-race", "lean-worker", "find the widget")

	if err := os.MkdirAll(filepath.Dir(minted.HarvestPath), 0o755); err != nil {
		t.Fatalf("mkdir harvest root: %v", err)
	}
	if err := syscall.Mkfifo(minted.HarvestPath, 0o600); err != nil {
		t.Fatalf("mkfifo harvest path: %v", err)
	}

	hopts := HarvestOptions{
		RegistryRoot:     opts.RegistryRoot,
		PendingRoot:      opts.PendingRoot,
		EnvelopeRoot:     opts.EnvelopeRoot,
		BlobRoot:         opts.BlobRoot,
		LogDir:           opts.LogDir,
		HarvestRoot:      opts.HarvestRoot,
		AgentsDir:        opts.AgentsDir,
		HarvestClaimRoot: filepath.Join(filepath.Dir(opts.RegistryRoot), "harvested"),
		Payload: SubagentStopPayload{
			SessionID:           "sess-harvest-update-race",
			AgentType:           "lean-worker",
			AgentID:             "agent-update-race",
			AgentTranscriptPath: "/some/path/subagents/agent-update-race.jsonl",
			HookEventName:       "SubagentStop",
		},
	}

	type harvestOutcome struct {
		result *HarvestResult
		err    error
	}
	harvestDone := make(chan harvestOutcome, 1)
	go func() {
		result, err := HarvestOnSubagentStop(hopts)
		harvestDone <- harvestOutcome{result: result, err: err}
	}()

	// A nonblocking FIFO writer opens only after Capture has opened its reader.
	// Capture happens after HarvestOnSubagentStop's initial registry.Load, so a
	// successful open is a witness for the exact stale-snapshot interval this
	// test needs rather than a timing hope.
	deadline := time.Now().Add(5 * time.Second)
	var writer *os.File
	for writer == nil {
		var err error
		writer, err = os.OpenFile(minted.HarvestPath, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ENXIO) {
			t.Fatalf("open FIFO writer: %v", err)
		}

		select {
		case outcome := <-harvestDone:
			t.Fatalf("harvest completed before Capture opened the FIFO: result=%+v err=%v", outcome.result, outcome.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("Capture never opened the FIFO within 5s; the stale-snapshot interval was not observed")
		}
		time.Sleep(10 * time.Millisecond)
	}

	const concurrentName = "written-after-harvest-load"
	if _, err := registry.Update(opts.RegistryRoot, minted.EngagementID, func(r *registry.Row) error {
		r.Name = concurrentName
		return nil
	}); err != nil {
		writer.Close()
		t.Fatalf("concurrent registry.Update: %v", err)
	}
	if _, err := writer.Write([]byte("the widget is in aisle 5")); err != nil {
		writer.Close()
		t.Fatalf("write FIFO harvest result: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close FIFO writer: %v", err)
	}

	select {
	case outcome := <-harvestDone:
		if outcome.err != nil {
			t.Fatalf("HarvestOnSubagentStop: %v", outcome.err)
		}
		if outcome.result == nil || !outcome.result.Captured {
			t.Fatalf("HarvestOnSubagentStop result = %+v, want a captured result", outcome.result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HarvestOnSubagentStop did not finish after Capture received FIFO data")
	}

	row, err := registry.Load(opts.RegistryRoot, minted.EngagementID)
	if err != nil {
		t.Fatalf("registry.Load: %v", err)
	}
	if row.Name != concurrentName {
		t.Fatalf("row.Name = %q, want %q — harvest's terminal write must merge its state fields with the concurrent writer's Name", row.Name, concurrentName)
	}
	if row.State != registry.StateIdle {
		t.Fatalf("row.State = %s, want idle", row.State)
	}
}
