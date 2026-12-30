package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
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

func reviewedJob(t *testing.T, n int) string {
	t.Helper()
	root, _, _ := resultFixture(t, "eng_reviewed", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "first answer"},
		fixtureTurn{turn: 2, status: envelope.StatusSuccess, body: "new answer"})
	setReviewedTurn(t, root, n)
	return root
}

func setReviewedTurn(t *testing.T, root string, n int) {
	t.Helper()
	if _, err := registry.Update(root, "eng_reviewed", func(row *registry.Row) error {
		row.Turns = n
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAckRequiresTheReviewedTurn(t *testing.T) {
	const id = "eng_reviewed"
	root := reviewedJob(t, 2)
	for _, args := range [][]string{{id, "--turn", "1"}, {"--turn=1", id}} {
		code, out, diag := ackRun(t, args...)
		if code != exitTransactionError || out != "" || !strings.Contains(diag, "job changed") || !strings.Contains(diag, "turn 1") || !strings.Contains(diag, "turn 2") || !strings.Contains(diag, "peer status "+id) || harvestedAt(t, root, id) != "" {
			t.Errorf("stale review: exit %d, out %q, diagnostic %q", code, out, diag)
		}
	}
	if code, _, diag := ackRun(t, id, "--turn", "2"); code != exitOK || harvestedAt(t, root, id) == "" {
		t.Fatalf("current turn: %d %s", code, diag)
	}
	before := harvestedAt(t, root, id)
	if code, _, diag := ackRun(t, id, "--turn=2"); code != exitOK || harvestedAt(t, root, id) != before {
		t.Fatalf("repeated ack: %d %s", code, diag)
	}
	if code, _, diag := ackRun(t, id, "--turn", "1"); code != exitTransactionError || !strings.Contains(diag, "job changed") || harvestedAt(t, root, id) != before {
		t.Fatalf("stale ack hidden as no-op: %d %s", code, diag)
	}
}

func TestAckRejectsAmbiguousTurns(t *testing.T) {
	root := reviewedJob(t, 2)
	for _, args := range [][]string{{"eng_reviewed", "--turn"}, {"eng_reviewed", "--turn", "-1"}, {"eng_reviewed", "--turn="}, {"eng_reviewed", "--turn=2", "--turn", "2"}, {"--turn", "2", "--all"}, {"--turn=2", "eng_reviewed", "eng_reviewed"}} {
		if code, _, diag := ackRun(t, args...); code != exitUsage || harvestedAt(t, root, "eng_reviewed") != "" {
			t.Fatalf("args %v: %d %s", args, code, diag)
		}
	}
}

func TestResultAckNeverMarksALaterTurnSeen(t *testing.T) {
	root := reviewedJob(t, 2)
	for _, format := range [][]string{nil, {"--raw"}, {"--json"}, {"--json", "--max-bytes", "9"}, {"--json", "--metadata-only"}} {
		args := append([]string{"eng_reviewed", "--turn", "1", "--ack"}, format...)
		code, body, diag := resultRun(t, args...)
		if code != exitTransactionError || !strings.Contains(diag, "job changed") || body == "" || strings.Contains(body, "new answer") || harvestedAt(t, root, "eng_reviewed") != "" {
			t.Errorf("%v stale read acknowledged: exit=%d diag=%s", format, code, diag)
		}
	}
}

func TestResultAckRechecksAfterDisplay(t *testing.T) {
	const id = "eng_reviewed"
	data := strings.Repeat("first answer ", 1<<16)
	root, _, _ := resultFixture(t, id, registry.StateIdle, fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: data})
	setReviewedTurn(t, root, 1)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	deadline := time.AfterFunc(10*time.Second, func() { reader.Close() })
	defer deadline.Stop()
	diag, err := os.CreateTemp(t.TempDir(), "diagnostic")
	if err != nil {
		t.Fatal(err)
	}
	defer diag.Close()
	done := make(chan int, 1)
	go func() {
		code := runResult([]string{id, "--raw", "--ack"}, writer, diag)
		writer.Close()
		done <- code
	}()
	var first [1]byte
	if _, err := io.ReadFull(reader, first[:]); err != nil {
		t.Fatal(err)
	}
	setReviewedTurn(t, root, 2)
	tail, err := io.ReadAll(reader)
	if err != nil || string(first[:])+string(tail) != data {
		t.Fatalf("reviewed bytes changed: %d %v", len(tail), err)
	}
	code := <-done
	msg := readFile(t, diag.Name())
	if code != exitTransactionError || !strings.Contains(msg, "job changed") || harvestedAt(t, root, id) != "" {
		t.Fatalf("turn advanced during ack: exit=%d %s", code, msg)
	}
}

func TestAckCountsAStoppedFollowUp(t *testing.T) {
	const id = "eng_stopped"
	root := ackFixture(t, map[string]registry.State{id: registry.StateError})
	envelopes := filepath.Join(filepath.Dir(root), "envelopes")
	t.Setenv("PEER_ENVELOPE_ROOT", envelopes)
	row, err := registry.Load(root, id)
	if err != nil {
		t.Fatal(err)
	}
	stopped := row.Turns + 1
	writeEnvelopeTurn(t, envelopes, id, stopped)

	if code, _, stderr := ackRun(t, id, "--turn", strconv.Itoa(row.Turns)); code == exitOK || harvestedAt(t, root, id) != "" {
		t.Fatalf("the earlier turn hid the stopped one: exit %d, stderr %q", code, stderr)
	}
	code, stdout, stderr := ackRun(t, id)
	if want := fmt.Sprintf("%s turn %d marked as seen\n", id, stopped); code != exitOK || stdout != want {
		t.Fatalf("bare ack = %d %q, want %q; stderr %q", code, stdout, want, stderr)
	}
	if code, _, stderr := ackRun(t, id, "--turn", strconv.Itoa(stopped)); code != exitOK {
		t.Fatalf("repeat of the stopped turn = %d; stderr %q", code, stderr)
	}
}

func TestAckCountsAFollowUpThatDiedWithoutARecord(t *testing.T) {
	const id = "eng_died"
	root, envelopes, _ := resultFixture(t, id, registry.StateError, fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "first answer"})
	if code, _, stderr := ackRun(t, id, "--turn", "1"); code == exitOK || !strings.Contains(stderr, "now turn 2") || harvestedAt(t, root, id) != "" {
		t.Fatalf("the answered turn hid the dead one: exit %d, stderr %q", code, stderr)
	}
	if l := statusLineOf(&status.Snapshot{EngagementID: id, State: registry.StateError, Turns: 1}, root, envelopes, time.Now()); l.turn != 2 {
		t.Errorf("status offers to mark turn %d", l.turn)
	}
	if code, stdout, stderr := ackRun(t, id); code != exitOK || stdout != id+" turn 2 marked as seen\n" {
		t.Fatalf("bare ack = %d %q; stderr %q", code, stdout, stderr)
	}
}

func writeEnvelopeTurn(t *testing.T, root, id string, turn int) {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(turn)+".json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
}
