package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type firstOutputStatus struct {
	Rows []struct {
		AttentionReason         string `json:"attention_reason"`
		AttentionElapsedSeconds *int   `json:"attention_elapsed_seconds"`
		Lease                   struct {
			FirstOutputAt string `json:"first_output_at"`
		} `json:"lease"`
	} `json:"rows"`
}

func startFakeSeat(t *testing.T, id string) (*supervisor.Handle, string, string) {
	t.Helper()
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	logDir := filepath.Join(root, "events")
	if err := registry.Create(registryRoot, statusTestRow(id, registry.StateInvoking)); err != nil {
		t.Fatalf("create row: %v", err)
	}
	handle, _, err := supervisor.Start(supervisor.Options{
		EngagementID:  id,
		DriverTier:    "process",
		LeaseDir:      registryRoot,
		TTL:           time.Minute,
		RenewInterval: time.Minute,
	})
	if err != nil {
		t.Fatalf("start fake seat lease: %v", err)
	}
	handle.SetProviderPid(os.Getpid())
	t.Cleanup(handle.Stop)
	return handle, registryRoot, logDir
}

func runStatusJSON(t *testing.T, id, registryRoot, logDir string) firstOutputStatus {
	t.Helper()
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{id, "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("status --json exit=%d stderr=%s", code, readFile(t, stderr.Name()))
	}
	var got firstOutputStatus
	if err := json.Unmarshal([]byte(readFile(t, stdout.Name())), &got); err != nil {
		t.Fatalf("decode status CLI output: %v", err)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("status rows=%d", len(got.Rows))
	}
	return got
}

func TestFirstOutputDeadlineSurfacesSlowSeatAndIgnoresPromptSeat(t *testing.T) {
	t.Setenv("PEER_FIRST_OUTPUT_DEADLINE", "1ms")

	slow, registryRoot, logDir := startFakeSeat(t, "eng_slow_first_output")
	done := make(chan struct{})
	release := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		<-release
		slow.SetFirstOutputAt(time.Now())
		close(done)
	}()
	time.Sleep(15 * time.Millisecond)

	before := runStatusJSON(t, "eng_slow_first_output", registryRoot, logDir)
	if before.Rows[0].AttentionReason != status.AttentionNoSeatOutput || before.Rows[0].AttentionElapsedSeconds == nil || *before.Rows[0].AttentionElapsedSeconds < 0 {
		t.Fatalf("slow-seat status=%+v, want decoded no_seat_output with elapsed time", before.Rows[0])
	}
	if lease, err := supervisor.LoadLease(registryRoot, "eng_slow_first_output"); err != nil || lease == nil {
		t.Fatalf("attention observation killed or lost the engagement lease: lease=%+v err=%v", lease, err)
	}

	humanOut, humanErr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{"eng_slow_first_output"}, humanOut, humanErr); code != exitOK {
		t.Fatalf("human status exit=%d stderr=%s", code, readFile(t, humanErr.Name()))
	}
	if out := readFile(t, humanOut.Name()); !strings.Contains(out, "quiet") || !strings.Contains(out, "note       no output for ") {
		t.Fatalf("human status lacks first-output attention: %s", out)
	}

	watchOut, watchErr := withFakeStdio(t, t.TempDir(), "")
	if code := runWatch([]string{"eng_slow_first_output", "--once"}, watchOut, watchErr); code != exitOK {
		t.Fatalf("watch exit=%d stderr=%s", code, readFile(t, watchErr.Name()))
	}
	if out := readFile(t, watchOut.Name()); !strings.Contains(out, "reason=no_seat_output") || !strings.Contains(out, "elapsed=") {
		t.Fatalf("watch lacks first-output attention and elapsed time: %q", out)
	}

	close(release)
	<-done
	after := runStatusJSON(t, "eng_slow_first_output", registryRoot, logDir)
	if after.Rows[0].AttentionReason != "" || after.Rows[0].AttentionElapsedSeconds != nil || after.Rows[0].Lease.FirstOutputAt == "" {
		t.Fatalf("status retained no-output attention after output arrived: %+v", after.Rows[0])
	}

	prompt, promptRegistry, promptLog := startFakeSeat(t, "eng_prompt_first_output")
	prompt.SetFirstOutputAt(time.Now())
	promptStatus := runStatusJSON(t, "eng_prompt_first_output", promptRegistry, promptLog)
	if promptStatus.Rows[0].AttentionReason != "" || promptStatus.Rows[0].AttentionElapsedSeconds != nil {
		t.Fatalf("prompt fake seat received no-output attention: %+v", promptStatus.Rows[0])
	}
}

func TestFirstOutputDeadlineZeroDisablesAttention(t *testing.T) {
	t.Setenv("PEER_FIRST_OUTPUT_DEADLINE", "0")
	_, registryRoot, logDir := startFakeSeat(t, "eng_disabled_first_output")
	time.Sleep(5 * time.Millisecond)
	got := runStatusJSON(t, "eng_disabled_first_output", registryRoot, logDir)
	if got.Rows[0].AttentionReason != "" || got.Rows[0].AttentionElapsedSeconds != nil {
		t.Fatalf("zero deadline did not disable attention: %+v", got.Rows[0])
	}
}
