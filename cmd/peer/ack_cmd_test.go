package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func ackFixture(t *testing.T, rows map[string]registry.State) string {
	t.Helper()
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	for id, state := range rows {
		row := statusTestRow(id, state)
		if state == registry.StateRetired {
			at := "2026-08-19T11:00:00Z"
			reason := "test"
			row.RetiredAt = &at
			row.RetireReason = &reason
		}
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "no-events"))
	return registryRoot
}

func ackRun(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	out, errf := withFakeStdio(t, dir, "")
	code = runAck(args, out, errf)
	out.Close()
	errf.Close()
	return code, readFile(t, filepath.Join(dir, "stdout")), readFile(t, filepath.Join(dir, "stderr"))
}

func harvestedAt(t *testing.T, root, id string) string {
	t.Helper()
	row, err := registry.Load(root, id)
	if err != nil {
		t.Fatalf("load %s: %v", id, err)
	}
	if row.HarvestedAt == nil {
		return ""
	}
	return *row.HarvestedAt
}

func TestAckRefusesARowStillInFlight(t *testing.T) {
	for _, state := range []registry.State{registry.StateInvoking, registry.StateMinting} {
		t.Run(string(state), func(t *testing.T) {
			root := ackFixture(t, map[string]registry.State{"eng_live": state})

			code, _, stderr := ackRun(t, "eng_live")
			if code == exitOK {
				t.Fatalf("acking a %s row exited OK; a run with no result cannot have had its result taken", state)
			}
			if !strings.Contains(stderr, "still running") {
				t.Fatalf("refusal did not say why: %q", stderr)
			}
			if got := harvestedAt(t, root, "eng_live"); got != "" {
				t.Fatalf("a refused ack still wrote harvested_at=%q", got)
			}
		})
	}
}

func TestAckRefusalNamesTheWayOut(t *testing.T) {
	ackFixture(t, map[string]registry.State{"eng_stranded": registry.StateInvoking})

	_, _, stderr := ackRun(t, "eng_stranded")
	if !strings.Contains(stderr, "peer ask kill") {
		t.Fatalf("refusal does not name the documented way out: %q", stderr)
	}
}

func TestAckAllSkipsLiveWorkAndAcknowledgesTheRest(t *testing.T) {
	root := ackFixture(t, map[string]registry.State{
		"eng_err_a": registry.StateError,
		"eng_err_b": registry.StateError,
		"eng_idle":  registry.StateIdle,
		"eng_live":  registry.StateInvoking,
	})

	code, stdout, stderr := ackRun(t, "--all")
	if code != exitOK {
		t.Fatalf("ack --all exit = %d, want exitOK; stderr=%s", code, stderr)
	}
	for _, id := range []string{"eng_err_a", "eng_err_b", "eng_idle"} {
		if harvestedAt(t, root, id) == "" {
			t.Errorf("%s was not acknowledged by --all", id)
		}
		if !strings.Contains(stdout, id) {
			t.Errorf("--all did not report %s on stdout: %q", id, stdout)
		}
	}
	if got := harvestedAt(t, root, "eng_live"); got != "" {
		t.Fatalf("--all acknowledged a row still in flight (harvested_at=%q) — this is the failure mode the precondition exists to prevent", got)
	}
	if !strings.Contains(stderr, "1 still running, skipped") {
		t.Fatalf("--all passed over live work SILENTLY; the caller is entitled to know: %q", stderr)
	}
}

func TestAckIsIdempotentAndKeepsTheOriginalTimestamp(t *testing.T) {
	root := ackFixture(t, map[string]registry.State{"eng_err": registry.StateError})

	if code, _, stderr := ackRun(t, "eng_err"); code != exitOK {
		t.Fatalf("first ack exit = %d; stderr=%s", code, stderr)
	}
	first := harvestedAt(t, root, "eng_err")
	if first == "" {
		t.Fatal("first ack wrote nothing")
	}
	info, err := os.Stat(filepath.Join(root, "eng_err.json"))
	if err != nil {
		t.Fatal(err)
	}

	code, _, stderr := ackRun(t, "eng_err")
	if code != exitOK {
		t.Fatalf("re-acking exit = %d, want exitOK — an already-acked row is a no-op, never an error; stderr=%s", code, stderr)
	}
	if got := harvestedAt(t, root, "eng_err"); got != first {
		t.Fatalf("harvested_at moved on a re-ack: %q -> %q", first, got)
	}
	if !strings.Contains(stderr, "nothing changed") {
		t.Fatalf("re-ack said nothing about the no-op: %q", stderr)
	}
	after, err := os.Stat(filepath.Join(root, "eng_err.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(info.ModTime()) {
		t.Fatal("a no-op ack rewrote the row on disk; registry.Update writes unconditionally unless mutate returns an error, so the no-write sentinel is load-bearing")
	}
}

func TestAckUndoPutsARowBackInThePile(t *testing.T) {
	root := ackFixture(t, map[string]registry.State{"eng_err": registry.StateError})

	if code, _, stderr := ackRun(t, "eng_err"); code != exitOK {
		t.Fatalf("ack exit = %d; stderr=%s", code, stderr)
	}
	if harvestedAt(t, root, "eng_err") == "" {
		t.Fatal("ack wrote nothing")
	}

	code, stdout, stderr := ackRun(t, "eng_err", "--undo")
	if code != exitOK {
		t.Fatalf("ack --undo exit = %d; stderr=%s", code, stderr)
	}
	if got := harvestedAt(t, root, "eng_err"); got != "" {
		t.Fatalf("harvested_at survived --undo: %q", got)
	}
	if !strings.Contains(stdout, "back on the list") {
		t.Fatalf("--undo did not report what it did: %q", stdout)
	}
}

func TestAckAcceptsSeveralIdsInOneCall(t *testing.T) {
	root := ackFixture(t, map[string]registry.State{
		"eng_a": registry.StateError,
		"eng_b": registry.StateIdle,
		"eng_c": registry.StateError,
	})

	if code, _, stderr := ackRun(t, "eng_a", "eng_b", "eng_c"); code != exitOK {
		t.Fatalf("multi-id ack exit = %d; stderr=%s", code, stderr)
	}
	for _, id := range []string{"eng_a", "eng_b", "eng_c"} {
		if harvestedAt(t, root, id) == "" {
			t.Errorf("%s was not acknowledged", id)
		}
	}
}

func TestAckRejectsTheArgumentShapesItCannotHonour(t *testing.T) {
	ackFixture(t, map[string]registry.State{"eng_err": registry.StateError})
	for _, args := range [][]string{
		{},
		{"--all", "eng_err"},
		{"--nope"},
	} {
		if code, _, _ := ackRun(t, args...); code != exitUsage {
			t.Errorf("runAck(%v) exit = %d, want exitUsage", args, code)
		}
	}
}

func TestAckReportsAnUnknownEngagement(t *testing.T) {
	ackFixture(t, map[string]registry.State{"eng_err": registry.StateError})
	code, _, stderr := ackRun(t, "eng_nope")
	if code != exitTransactionError {
		t.Fatalf("acking an unknown id exit = %d, want exitTransactionError", code)
	}
	if !strings.Contains(stderr, "eng_nope") {
		t.Fatalf("stderr did not name the unknown id: %q", stderr)
	}
}

func TestAckedRowsLeaveTheStatusSurfaces(t *testing.T) {
	ackFixture(t, map[string]registry.State{"eng_err": registry.StateError})

	statusRun := func(args ...string) string {
		t.Helper()
		dir := t.TempDir()
		out, errf := withFakeStdio(t, dir, "")
		if code := runStatus(args, out, errf); code != exitOK {
			t.Fatalf("runStatus(%v) exit = %d; stderr=%s", args, code, readFile(t, filepath.Join(dir, "stderr")))
		}
		out.Close()
		errf.Close()
		return readFile(t, filepath.Join(dir, "stdout"))
	}

	if got := statusRun(); !strings.Contains(got, "eng_err") {
		t.Fatalf("positive control failed — the unacknowledged error is not in the default listing:\n%s", got)
	}
	if got := statusRun("--reconcile-line"); !strings.Contains(got, "eng_err") {
		t.Fatalf("positive control failed — the unacknowledged error is not in the reconciliation line: %q", got)
	}

	if code, _, stderr := ackRun(t, "eng_err"); code != exitOK {
		t.Fatalf("ack exit = %d; stderr=%s", code, stderr)
	}

	listing := statusRun()
	if strings.Contains(listing, "eng_err") {
		t.Fatalf("acknowledged row still in the default listing:\n%s", listing)
	}
	if !strings.Contains(listing, "1 older  peer status --all") {
		t.Fatalf("the listing hid a row without saying so:\n%s", listing)
	}
	if got := statusRun("--all"); !strings.Contains(got, "eng_err") {
		t.Fatalf("--all no longer shows the acknowledged row; acking is not deleting:\n%s", got)
	}
	if got := statusRun("--reconcile-line"); strings.TrimSpace(got) != "" {
		t.Fatalf("session start still reports an acknowledged row: %q", got)
	}
}

func TestAckedRowsAreNotNewsToWatch(t *testing.T) {
	ackFixture(t, map[string]registry.State{"eng_err": registry.StateError})

	watchRun := func(args ...string) string {
		t.Helper()
		dir := t.TempDir()
		out, errf := withFakeStdio(t, dir, "")
		if code := runWatch(args, out, errf); code != exitOK {
			t.Fatalf("runWatch(%v) exit = %d; stderr=%s", args, code, readFile(t, filepath.Join(dir, "stderr")))
		}
		out.Close()
		errf.Close()
		return readFile(t, filepath.Join(dir, "stdout"))
	}

	if got := watchRun("--replay", "--once"); !strings.Contains(got, "eng_err") {
		t.Fatalf("positive control failed — --replay does not report an unacknowledged errored row: %q", got)
	}

	if code, _, stderr := ackRun(t, "eng_err"); code != exitOK {
		t.Fatalf("ack exit = %d; stderr=%s", code, stderr)
	}

	if got := watchRun("--replay", "--once"); strings.Contains(got, "eng_err") {
		t.Fatalf("--replay still reports an acknowledged row: %q", got)
	}

	if got := watchRun("eng_err", "--once"); !strings.Contains(got, "eng_err") {
		t.Fatalf("watching an acknowledged row BY NAME reported nothing: %q", got)
	}
}
