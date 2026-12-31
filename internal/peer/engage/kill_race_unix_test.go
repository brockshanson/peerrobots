//go:build unix

package engage

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func mintKillTestAsk(t *testing.T, state registry.State) AskOptions {
	t.Helper()
	opts := testOpts(t, "an ask to stop")
	opts.engagementID = "eng_ask_kill_race"
	if _, err := MintAskContext(context.Background(), opts, &fakeLauncher{seat: "codex"}); err != nil {
		t.Fatal(err)
	}
	setKillTestState(t, opts.RegistryRoot, opts.engagementID, state)
	return opts
}

func setKillTestState(t *testing.T, root, id string, state registry.State) {
	t.Helper()
	if _, err := registry.Update(root, id, func(row *registry.Row) error { row.State = state; return nil }); err != nil {
		t.Fatal(err)
	}
}

func allowWorkerStart(t *testing.T) {
	was := workerStartGrace
	workerStartGrace = 10 * time.Second
	t.Cleanup(func() { workerStartGrace = was })
}

func startKillTestWorker(t *testing.T, root, receipt, id string) (pid int, seenWhenStopped func() string) {
	t.Helper()
	lock, dir := filepath.Join(root, id+".lock"), t.TempDir()
	seen, ready := filepath.Join(dir, "seen"), filepath.Join(dir, "ready")
	worker := exec.Command("sh", "-c", `trap '{ test -e "$1" && echo locked; cat "$2"; } > "$3" 2>&1; exit 0' TERM; : > "$4"; while :; do sleep 0.05; done`, "sh", lock, receipt, seen, ready)
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = worker.Wait(); close(ended) }()
	t.Cleanup(func() { _ = worker.Process.Kill(); <-ended })
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the worker did not start")
		}
	}
	return worker.Process.Pid, func() string {
		t.Helper()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("the worker still runs")
		}
		data, err := os.ReadFile(seen)
		if err != nil {
			t.Fatalf("the worker was not asked to stop: %v", err)
		}
		return string(data)
	}
}

func wantKillTestRow(t *testing.T, root, id string, state registry.State) {
	t.Helper()
	row, err := registry.Load(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != state {
		t.Fatalf("the row says %s, want %s", row.State, state)
	}
}

func TestAskKillStopsAWorkerThatStartsMeanwhile(t *testing.T) {
	allowWorkerStart(t)
	opts := mintKillTestAsk(t, registry.StateMinting)
	pid, seenWhenStopped := startKillTestWorker(t, opts.RegistryRoot, filepath.Join(opts.EnvelopeRoot, opts.engagementID, "1.json"), opts.engagementID)
	leased := make(chan struct{})
	opts.afterKillLoad = func() {
		setKillTestState(t, opts.RegistryRoot, opts.engagementID, registry.StateInvoking)
		time.AfterFunc(200*time.Millisecond, func() {
			defer close(leased)
			writeTestLease(t, opts.RegistryRoot, opts.engagementID, pid)
		})
	}
	result, err := KillAsk(opts, nil, opts.engagementID)
	<-leased
	if err != nil || !result.Signaled || result.NoOp {
		t.Fatalf("KillAsk = %+v, %v", result, err)
	}
	seenWhenStopped()
	wantKillTestRow(t, opts.RegistryRoot, opts.engagementID, registry.StateRetired)
}

func TestAskKillSavesTheCancelBeforeItStopsTheWorker(t *testing.T) {
	opts := mintKillTestAsk(t, registry.StateInvoking)
	pid, seenWhenStopped := startKillTestWorker(t, opts.RegistryRoot, filepath.Join(opts.EnvelopeRoot, opts.engagementID, "1.json"), opts.engagementID)
	writeTestLease(t, opts.RegistryRoot, opts.engagementID, pid)
	result, err := KillAsk(opts, nil, opts.engagementID)
	if err != nil || !result.Signaled {
		t.Fatalf("KillAsk = %+v, %v", result, err)
	}
	if seen := seenWhenStopped(); !strings.HasPrefix(seen, "locked\n") || !strings.Contains(seen, `"cancelled"`) {
		t.Fatalf("the worker could still record its own end: %s", seen)
	}
	wantKillTestRow(t, opts.RegistryRoot, opts.engagementID, registry.StateRetired)
}

func TestAskKillStopsAnAgentThatOutlivedItsCancel(t *testing.T) {
	opts := mintKillTestAsk(t, registry.StateInvoking)
	pid, seenWhenStopped := startKillTestWorker(t, opts.RegistryRoot, filepath.Join(opts.EnvelopeRoot, opts.engagementID, "1.json"), opts.engagementID)
	setKillTestState(t, opts.RegistryRoot, opts.engagementID, registry.StateIdle)
	writeTestLease(t, opts.RegistryRoot, opts.engagementID, pid)
	if result, err := KillAsk(opts, nil, opts.engagementID); err != nil || !result.NoOp || result.Signaled {
		t.Fatalf("KillAsk of an answered ask = %+v, %v", result, err)
	}
	if _, err := registry.Update(opts.RegistryRoot, opts.engagementID, func(row *registry.Row) error {
		reason := askCancelled
		row.State, row.RetireReason = registry.StateRetired, &reason
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if result, err := KillAsk(opts, nil, opts.engagementID); err != nil || result.NoOp || !result.Signaled || result.Outcome != askCancelled {
		t.Fatalf("KillAsk = %+v, %v", result, err)
	}
	seenWhenStopped()
	if result, err := KillAsk(opts, nil, opts.engagementID); err != nil || !result.NoOp {
		t.Fatalf("the next KillAsk = %+v, %v", result, err)
	}
}

func TestConfirmStrandedLeavesAWorkerThatIsStarting(t *testing.T) {
	allowWorkerStart(t)
	opts := mintKillTestAsk(t, registry.StateInvoking)
	leased := make(chan struct{})
	time.AfterFunc(200*time.Millisecond, func() {
		defer close(leased)
		writeTestLease(t, opts.RegistryRoot, opts.engagementID, os.Getpid())
	})
	_, err := ConfirmStrandedAsk(opts, nil, opts.engagementID)
	<-leased
	if err == nil || !strings.Contains(err.Error(), "live local lease") {
		t.Fatalf("ConfirmStrandedAsk error = %v", err)
	}
	wantKillTestRow(t, opts.RegistryRoot, opts.engagementID, registry.StateInvoking)
}

func TestHireKillStopsAWorkerThatStartsMeanwhile(t *testing.T) {
	allowWorkerStart(t)
	opts := testHireOpts(t, gitTestRepo(t))
	hired, err := Hire(context.Background(), opts, &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)})
	if err != nil {
		t.Fatal(err)
	}
	id := hired.Voices[0].EngagementID
	setKillTestState(t, opts.RegistryRoot, id, registry.StateInvoking)
	pid, seenWhenStopped := startKillTestWorker(t, opts.RegistryRoot, filepath.Join(opts.EnvelopeRoot, id, "1.json"), id)
	leased := make(chan struct{})
	time.AfterFunc(200*time.Millisecond, func() {
		defer close(leased)
		writeTestLease(t, opts.RegistryRoot, id, pid)
	})
	result, err := KillParentHire(context.Background(), opts, newTestEvents(t, opts), id, false)
	<-leased
	if err != nil || len(result.Voices) != 1 || !result.Voices[0].Signalled {
		t.Fatalf("KillParentHire = %+v, %v", result, err)
	}
	if seen := seenWhenStopped(); !strings.HasPrefix(seen, "locked\n") {
		t.Fatalf("the worker could still record its own end: %s", seen)
	}
	wantKillTestRow(t, opts.RegistryRoot, id, registry.StateError)
}

func TestAskKillWaitsForABusyRow(t *testing.T) {
	opts := mintKillTestAsk(t, registry.StateMinting)
	lock := filepath.Join(opts.RegistryRoot, opts.engagementID+".lock")
	if err := os.WriteFile(lock, []byte("1.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(800*time.Millisecond, func() { _ = os.Remove(lock) })
	if result, err := KillAsk(opts, nil, opts.engagementID); err != nil || result.NoOp {
		t.Fatalf("KillAsk = %+v, %v", result, err)
	}
	wantKillTestRow(t, opts.RegistryRoot, opts.engagementID, registry.StateRetired)
}

func TestAskKillThatCannotStopTheWorkerDoesNotSayCancelled(t *testing.T) {
	if syscall.Kill(1, 0) == nil {
		t.Skip("this user may signal process 1")
	}
	opts := mintKillTestAsk(t, registry.StateInvoking)
	writeTestLease(t, opts.RegistryRoot, opts.engagementID, 1)
	if result, err := KillAsk(opts, nil, opts.engagementID); err == nil {
		t.Fatalf("KillAsk = %+v, want an error", result)
	}
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateInvoking || row.RetireReason != nil || row.RetiredAt != nil {
		t.Fatalf("the row says %s, %v", row.State, row.RetireReason)
	}
	if has, err := hasAskReceipt(opts.EnvelopeRoot, opts.engagementID, 1); has || err != nil {
		t.Fatalf("a cancellation receipt is left: %v, %v", has, err)
	}
}

func TestAWorkerThatEndsBeforeItsSignalIsNoFailure(t *testing.T) {
	dir, ended := t.TempDir(), exec.Command("true")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	writeTestLease(t, dir, "eng_ended", ended.Process.Pid)
	asked := 0
	if _, err := killVoiceProcess(dir, "eng_ended", func(int) bool { asked++; return asked == 1 }, time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestAnAnswerThatMeetsASavedCancelIsKept(t *testing.T) {
	opts := mintKillTestAsk(t, registry.StateInvoking)
	var said bytes.Buffer
	opts.Stderr = &said
	row, err := registry.Load(opts.RegistryRoot, opts.engagementID)
	if err != nil {
		t.Fatal(err)
	}
	if saved := storeAskCancellation(opts, row, time.Now().UTC().Format(time.RFC3339)); saved.err != nil {
		t.Fatal(saved.err)
	}
	answer := successEnvelope(t)
	answer.EngagementID, answer.Turn = opts.engagementID, 1
	if _, err := harvest(opts, row, nil, answer, nil, "", ArtifactContractNotApplied, nil, ""); err == nil {
		t.Fatal("the answer replaced the cancellation receipt")
	}
	if !strings.Contains(said.String(), "record saved at ") {
		t.Fatalf("the answer was lost: %q", said.String())
	}
}
