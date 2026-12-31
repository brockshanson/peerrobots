package engage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// The kill reads "minting", then waits for the row's lock until the row says "invoking".
func TestAskKill_ReadsTheRowAgainWhenTheWorkerStartsMeanwhile(t *testing.T) {
	opts := testOpts(t, "kill during start")
	opts.engagementID = "eng_ask_kill_during_start"
	if _, err := MintAskContext(context.Background(), opts, &fakeLauncher{seat: "codex"}); err != nil {
		t.Fatal(err)
	}
	events, err := pevent.NewWriter(opts.LogDir, "session", "run")
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(opts.RegistryRoot, opts.engagementID)
	if err := os.WriteFile(base+".lock", []byte("worker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		result *AskKillResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := KillAsk(opts, events, opts.engagementID)
		done <- outcome{result, err}
	}()
	time.Sleep(100 * time.Millisecond)
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatal(err)
	}
	row.State = registry.StateInvoking
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base+".json", data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(base + ".lock"); err != nil {
		t.Fatal(err)
	}
	got := <-done
	after, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatal(err)
	}
	if got.err == nil && got.result.Outcome == "cancelled" && !got.result.Signaled {
		t.Fatalf("kill said cancelled and signalled nobody, though the agent was starting; row=%s", after.State)
	}
}
