package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestAskWaitTimeoutObjectsAreRealForConformance(t *testing.T) {
	h := newAskTimeoutEnv(t)
	h.holdWorkerExits(t)
	t.Cleanup(func() { _ = os.WriteFile(h.release, nil, 0o644) })

	askOut, askErr, code := h.run(t, "ask", "codex", "slow work", "--timeout=1s", "--json")
	if code != exitWaitTimeout {
		t.Fatalf("peer ask --timeout --json exit=%d, want %d: stderr=%s stdout=%s", code, exitWaitTimeout, askErr, askOut)
	}
	var askTimeout map[string]interface{}
	if err := json.Unmarshal([]byte(askOut), &askTimeout); err != nil {
		t.Fatalf("peer ask --timeout --json is not JSON: %v: %s", err, askOut)
	}
	id, _ := askTimeout["engagement_id"].(string)
	nextCheck, nextCheckOK := askTimeout["next_check_after_seconds"].(float64)
	hint, hintOK := askTimeout["hint"].(string)
	if askTimeout["kind"] != "timeout" || id == "" || !nextCheckOK || nextCheck <= 0 || !hintOK || hint == "" {
		t.Fatalf("peer ask timeout receipt lacks a usable polling recovery contract: %v", askTimeout)
	}

	waitOut, waitErr, code := h.run(t, "wait", id, "--json", "--timeout", "1s")
	if code != exitWaitTimeout {
		t.Fatalf("peer wait --json --timeout exit=%d, want %d: stderr=%s stdout=%s", code, exitWaitTimeout, waitErr, waitOut)
	}
	var waitTimeout map[string]interface{}
	if err := json.Unmarshal([]byte(waitOut), &waitTimeout); err != nil {
		t.Fatalf("peer wait --json --timeout is not JSON: %v: %s", err, waitOut)
	}
	if rows, ok := waitTimeout["rows"].([]interface{}); !ok || len(rows) != 1 {
		t.Fatalf("peer wait timeout rows = %v, want the running engagement", waitTimeout["rows"])
	}
	freshness, freshnessOK := waitTimeout["freshness"].(map[string]interface{})
	waitNextCheck, waitNextCheckOK := freshness["next_check_after_seconds"].(float64)
	if !freshnessOK || !waitNextCheckOK || waitNextCheck <= 0 {
		t.Fatalf("peer wait timeout receipt lacks a usable polling cadence: %v", waitTimeout)
	}

	if dir := os.Getenv("PEER_ASK_WAIT_CONFORMANCE_DUMP_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("make timeout conformance dump directory: %v", err)
		}
		for name, output := range map[string]string{
			"ask-timeout.json":  askOut,
			"wait-timeout.json": waitOut,
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(output), 0o600); err != nil {
				t.Fatalf("write timeout conformance output %s: %v", name, err)
			}
		}
	}

	h.releaseProvider(t)
	waitForDetachedTerminalState(t, h.registryRoot, id, registry.StateIdle, h.workerDoneDir)
}
