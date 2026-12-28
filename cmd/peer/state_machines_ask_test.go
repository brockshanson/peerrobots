package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func mintDetachedAskWithoutWorker(t *testing.T, spawnErr error) (id, root string, code int) {
	t.Helper()
	oldResolve := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = oldResolve })
	_, out, errout, root := askJSONHarness(t, "success")
	oldStart := startAskWorkerProcess
	t.Cleanup(func() { startAskWorkerProcess = oldStart })
	startAskWorkerProcess = func(*exec.Cmd) error { return spawnErr }
	code = runAsk([]string{"codex", "brief", "--json", "--detach"}, out, errout)
	got := oneAskJSONObject(t, readFile(t, out.Name()))
	id, _ = got["engagement_id"].(string)
	if id == "" {
		t.Fatalf("no engagement id in %#v (stderr=%s)", got, readFile(t, errout.Name()))
	}
	return id, filepath.Join(root, "registry"), code
}

func TestAskDetach_SpawnFailureTerminalizesTheRow(t *testing.T) {
	id, registryRoot, code := mintDetachedAskWithoutWorker(t, errors.New("fixture spawn failed"))
	if code != exitTransactionError {
		t.Fatalf("exit=%d, want %d", code, exitTransactionError)
	}
	row, err := registry.Load(registryRoot, id)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.State != registry.StateError {
		t.Fatalf("row state after worker spawn failure = %s, want error", row.State)
	}
}

func TestAskWorker_EarlyExitTerminalizesTheRow(t *testing.T) {
	id, registryRoot, code := mintDetachedAskWithoutWorker(t, nil)
	if code != exitOK {
		t.Fatalf("detached mint exit=%d", code)
	}
	resolveAskLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return nil, "", "", errors.New("fixture: seat no longer resolves")
	}
	errout, err := os.CreateTemp(t.TempDir(), "worker-stderr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = errout.Close() })
	if got := runAskWorker([]string{id}, nil, errout); got != exitTransactionError {
		t.Fatalf("worker exit=%d, want %d", got, exitTransactionError)
	}
	row, err := registry.Load(registryRoot, id)
	if err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.State != registry.StateError {
		t.Fatalf("row state after worker early exit = %s, want error", row.State)
	}
}

func TestMultiAskWait_ReturnsOnAbandonedChildWithNoDeadline(t *testing.T) {
	id, registryRoot, _ := mintDetachedAskWithoutWorker(t, nil)
	if _, err := registry.Update(registryRoot, id, func(r *registry.Row) error {
		r.State = registry.StateInvoking
		return nil
	}); err != nil {
		t.Fatalf("advance row: %v", err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	lease := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       id,
		Pid:                999999,
		Host:               host,
		ClockSource:        "test",
		RenewedAt:          past,
		LeaseExpiresAt:     past,
		LeaseTTLSeconds:    60,
		RenewalCount:       1,
	}
	raw, err := json.Marshal(&lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(registryRoot, id+".lease.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		waitForAskChildren(registryRoot, []*engage.AskResult{{EngagementID: id}}, []time.Duration{0}, time.Now(), map[string]bool{})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("multi-ask wait still polling a child whose lease is abandoned")
	}
}
