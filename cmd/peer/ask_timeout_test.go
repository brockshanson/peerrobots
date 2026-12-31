package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type askTimeoutEnv struct {
	bin, root, registryRoot, release, sentinel, workerDoneDir string
	env                                                       []string
	heldWorkerExitIDs                                         []string
}

func newAskTimeoutEnv(t *testing.T) *askTimeoutEnv {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}
	root := t.TempDir()
	h := &askTimeoutEnv{
		bin:           bin,
		root:          root,
		registryRoot:  filepath.Join(root, "registry"),
		release:       filepath.Join(root, "release-provider"),
		sentinel:      filepath.Join(root, "provider-engagement-id"),
		workerDoneDir: filepath.Join(root, "worker-done"),
	}
	if err := os.MkdirAll(h.workerDoneDir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.env = append(os.Environ(),
		detachHelperEnv+"=1",
		"PEERROBOTS_DIR="+root,
		"PEER_REGISTRY_ROOT="+h.registryRoot,
		"PEER_BLOB_ROOT="+filepath.Join(root, "blobs"),
		"PEER_ENVELOPE_ROOT="+filepath.Join(root, "envelopes"),
		"PEER_SCRATCH_ROOT="+filepath.Join(root, "scratch"),
		"PEERROBOTS_LOG_DIR="+filepath.Join(root, "events"),
		"PEER_TEST_DETACH_RELEASE="+h.release,
		"PEER_TEST_DETACH_SENTINEL="+h.sentinel,
		detachedWorkerDoneDirEnv+"="+h.workerDoneDir,
	)
	return h
}

func (h *askTimeoutEnv) run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(h.bin, append([]string{"-test.run=^$", "--"}, args...)...)
	cmd.Env = h.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("exec %v: %v", args, err)
		}
		code = exitErr.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

func (h *askTimeoutEnv) holdWorkerExits(t *testing.T) {
	t.Helper()
	h.env = append(h.env, detachedWorkerExitGateEnv+"=1")
	t.Cleanup(func() {
		ids := h.heldWorkerExitIDs
		if len(ids) == 0 {
			entries, _ := os.ReadDir(h.registryRoot)
			for _, e := range entries {
				name := e.Name()
				if !strings.HasPrefix(name, "eng_") || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".lease.json") {
					continue
				}
				ids = append(ids, strings.TrimSuffix(name, ".json"))
			}
		}
		var unfinished []string
		for _, id := range ids {
			if _, err := os.Stat(filepath.Join(h.workerDoneDir, id+".done")); err != nil {
				unfinished = append(unfinished, id)
			}
		}
		if len(unfinished) == 0 {
			return
		}
		t.Errorf("test ended before its detached worker finished %v: it never ran the lease-release wait", unfinished)
		_ = os.WriteFile(h.release, []byte("go"), 0o644)
		for _, id := range unfinished {
			_ = os.WriteFile(filepath.Join(h.workerDoneDir, id+".release"), []byte("go"), 0o600)
		}
		for _, id := range unfinished {
			waitForFile(t, filepath.Join(h.workerDoneDir, id+".done"))
		}
	})
}

func (h *askTimeoutEnv) holdWorkerExitIDs(ids ...string) {
	h.heldWorkerExitIDs = append([]string(nil), ids...)
}

func (h *askTimeoutEnv) withoutWorkerExitTracking() *askTimeoutEnv {
	clone := *h
	clone.env = make([]string, 0, len(h.env))
	for _, pair := range h.env {
		if strings.HasPrefix(pair, detachedWorkerExitGateEnv+"=") || strings.HasPrefix(pair, detachedWorkerDoneDirEnv+"=") {
			continue
		}
		clone.env = append(clone.env, pair)
	}
	return &clone
}

func (h *askTimeoutEnv) releaseProvider(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(h.release, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
}

var engagementIDPattern = regexp.MustCompile(`eng_[A-Za-z0-9_-]+`)

func TestAskTimeout_ExpiryExits6NamesIDAndTurnKeepsRunning(t *testing.T) {
	h := newAskTimeoutEnv(t)
	t.Cleanup(func() { _ = os.WriteFile(h.release, nil, 0o644) })

	stdout, stderr, code := h.run(t, "ask", "codex", "slow work", "--timeout", "1s")
	if code != exitWaitTimeout {
		t.Fatalf("ask --timeout exit=%d, want %d; stderr=%s", code, exitWaitTimeout, stderr)
	}
	if stdout != "" {
		t.Fatalf("human-mode expiry wrote stdout %q; the id belongs on stderr", stdout)
	}
	id := engagementIDPattern.FindString(stderr)
	if id == "" {
		t.Fatalf("expiry stderr names no engagement id: %q", stderr)
	}
	if !strings.Contains(stderr, "peer result "+id) || !strings.Contains(stderr, "still running") {
		t.Fatalf("expiry stderr lacks the still-running hint for %s: %q", id, stderr)
	}

	row, err := registry.LoadForReading(h.registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateInvoking {
		t.Fatalf("after expiry the engagement is %s, want still %s", row.State, registry.StateInvoking)
	}
	if _, err := os.Stat(h.sentinel); !os.IsNotExist(err) {
		t.Fatalf("provider finished before release (sentinel stat=%v)", err)
	}

	h.releaseProvider(t)
	waitForDetachedTerminalState(t, h.registryRoot, id, registry.StateIdle, h.workerDoneDir)

	out, errOut, rcode := h.run(t, "result", id)
	if rcode != exitOK || out != "detached response\n" {
		t.Fatalf("peer result %s exit=%d stdout=%q stderr=%s; want the late answer", id, rcode, out, errOut)
	}
}

func TestAskTimeout_ExpiryThenKillCancels(t *testing.T) {
	h := newAskTimeoutEnv(t)
	t.Cleanup(func() { _ = os.WriteFile(h.release, nil, 0o644) })

	_, stderr, code := h.run(t, "ask", "codex", "slow work", "--timeout", "5s")
	if code != exitWaitTimeout {
		t.Fatalf("ask --timeout exit=%d, want %d; stderr=%s", code, exitWaitTimeout, stderr)
	}
	id := engagementIDPattern.FindString(stderr)
	if id == "" {
		t.Fatalf("expiry stderr names no engagement id: %q", stderr)
	}
	row, err := registry.LoadForReading(h.registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != registry.StateInvoking {
		t.Fatalf("after expiry the engagement is %s, want still %s", row.State, registry.StateInvoking)
	}
	lease := waitForLease(t, h.registryRoot, id)
	if lease.Pid <= 0 {
		t.Fatalf("live worker lease = %+v; want a signalable pid", lease)
	}

	killOut, killErr, killCode := h.run(t, "ask", "kill", id, "--json")
	if killCode != exitOK {
		t.Fatalf("peer ask kill %s exit=%d stdout=%q stderr=%s", id, killCode, killOut, killErr)
	}
	var killed askKillOutput
	if err := json.Unmarshal([]byte(killOut), &killed); err != nil {
		t.Fatalf("peer ask kill --json output is not JSON: %v %q", err, killOut)
	}
	if killed.Outcome != "cancelled" || !killed.Signaled || killed.EngagementID != id {
		t.Fatalf("peer ask kill --json = %+v, want the timed-out worker cancelled", killed)
	}
	// This is the real `peer wait` binary, not runWait in-process. A killed
	// worker cannot run the deferred test receipt (SIGKILL is intentional),
	// so the cancellation event plus released lease are its terminal boundary.
	waitOut, waitErr, waitCode := h.run(t, "wait", id, "--json", "--timeout=60s")
	if waitCode != exitOK {
		t.Fatalf("peer wait after kill exit=%d stdout=%q stderr=%s", waitCode, waitOut, waitErr)
	}
	var waited struct {
		Rows []struct {
			State string          `json:"state"`
			Lease json.RawMessage `json:"lease"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(waitOut), &waited); err != nil || len(waited.Rows) != 1 || waited.Rows[0].State != string(registry.StateRetired) || string(waited.Rows[0].Lease) != "null" {
		t.Fatalf("peer wait after kill = %q decoded=%+v err=%v, want retired and lease:null", waitOut, waited, err)
	}
	waitForDetachedState(t, h.registryRoot, id, registry.StateRetired)
	waitForDetachedWorkerExit(t, lease.Pid)

	// A cancellation is not merely a row rewrite. Releasing the fake provider
	// after the kill gives any surviving detached worker every opportunity to
	// harvest success; it must remain retired and produce no success receipt.
	h.releaseProvider(t)
	assertNoSuccessReceipt(t, filepath.Join(h.root, "envelopes"), id, 750*time.Millisecond)
	if _, err := os.Stat(h.sentinel); !os.IsNotExist(err) {
		t.Fatalf("provider reached its post-release sentinel after ask kill (stat=%v)", err)
	}
	row, err = registry.LoadForReading(h.registryRoot, id)
	if err != nil {
		t.Fatalf("load row after provider release: %v", err)
	}
	if row.State != registry.StateRetired {
		t.Fatalf("provider release after kill changed row state to %s, want retired", row.State)
	}
}

func TestWait_DetachedAskRealBinary(t *testing.T) {
	h := newAskTimeoutEnv(t)
	stdout, stderr, code := h.run(t, "ask", "--detach", "codex", "slow work")
	if code != exitOK {
		t.Fatalf("detached ask exit=%d stdout=%q stderr=%s", code, stdout, stderr)
	}
	id := strings.TrimSpace(stdout)
	if !engagementIDPattern.MatchString(id) {
		t.Fatalf("detached ask id=%q", id)
	}
	h.releaseProvider(t)

	waitOut, waitErr, waitCode := h.run(t, "wait", id, "--json", "--timeout=60s")
	if waitCode != exitOK {
		t.Fatalf("peer wait exit=%d stdout=%q stderr=%s", waitCode, waitOut, waitErr)
	}
	var waited struct {
		Rows []struct {
			State         string          `json:"state"`
			Lease         json.RawMessage `json:"lease"`
			LastEventType string          `json:"last_event_type"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(waitOut), &waited); err != nil || len(waited.Rows) != 1 || waited.Rows[0].State != string(registry.StateIdle) || string(waited.Rows[0].Lease) != "null" || waited.Rows[0].LastEventType == "" {
		t.Fatalf("peer wait = %q decoded=%+v err=%v, want idle, a recorded event, and lease:null", waitOut, waited, err)
	}
	waitForDetachedTerminalState(t, h.registryRoot, id, registry.StateIdle, h.workerDoneDir)
}

func assertNoSuccessReceipt(t *testing.T, envelopeRoot, id string, observeFor time.Duration) {
	t.Helper()
	deadline := time.Now().Add(observeFor)
	for time.Now().Before(deadline) {
		turns, err := envelope.Turns(envelopeRoot, id)
		if err != nil {
			t.Fatalf("list receipts after kill: %v", err)
		}
		for _, turn := range turns {
			receipt, err := envelope.ReadTurn(envelopeRoot, id, turn)
			if err != nil {
				t.Fatalf("read receipt turn %d after kill: %v", turn, err)
			}
			if receipt.Status == envelope.StatusSuccess {
				t.Fatalf("provider release wrote success receipt turn %d after ask kill", turn)
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestAskTimeout_JSONExpiryCarriesID(t *testing.T) {
	h := newAskTimeoutEnv(t)
	t.Cleanup(func() { _ = os.WriteFile(h.release, nil, 0o644) })

	stdout, stderr, code := h.run(t, "ask", "codex", "slow work", "--timeout=1s", "--json")
	if code != exitWaitTimeout {
		t.Fatalf("ask --timeout --json exit=%d, want %d; stderr=%s", code, exitWaitTimeout, stderr)
	}
	var got askTimeoutOutput
	dec := json.NewDecoder(strings.NewReader(stdout))
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("expiry stdout is not JSON: %v %q", err, stdout)
	}
	if dec.More() {
		t.Fatalf("expiry stdout has more than one JSON value: %q", stdout)
	}
	if got.Kind != "timeout" || !got.StillRunning || got.Timeout != "1s" {
		t.Fatalf("expiry JSON = %+v, want kind timeout, still_running, timeout 1s", got)
	}
	if !engagementIDPattern.MatchString(got.EngagementID) || !strings.Contains(stderr, got.EngagementID) {
		t.Fatalf("JSON engagement_id %q missing or not the one on stderr %q", got.EngagementID, stderr)
	}

	h.releaseProvider(t)
	waitForDetachedTerminalState(t, h.registryRoot, got.EngagementID, registry.StateIdle, h.workerDoneDir)
}

func TestResultJSONRestoresFirstAskAdmissionCustody(t *testing.T) {
	h := newAskTimeoutEnv(t)
	h.holdWorkerExits(t)
	t.Cleanup(func() { _ = os.WriteFile(h.release, nil, 0o644) })

	stdout, stderr, code := h.run(t, "ask", "codex", "slow custody", "--timeout=1s", "--json")
	if code != exitWaitTimeout {
		t.Fatalf("ask timeout exit=%d stderr=%s", code, stderr)
	}
	var timedOut askTimeoutOutput
	if err := json.Unmarshal([]byte(stdout), &timedOut); err != nil {
		t.Fatalf("timed-out ask JSON: %v\n%s", err, stdout)
	}
	if timedOut.Budget == nil || timedOut.Budget.Decision == nil || timedOut.Budget.Source != "admission" {
		t.Fatalf("timed-out ask has no live admission custody: %+v", timedOut.Budget)
	}

	h.releaseProvider(t)
	waitForDetachedTerminalState(t, h.registryRoot, timedOut.EngagementID, registry.StateIdle, h.workerDoneDir)
	replay, replayErr, replayCode := h.run(t, "result", timedOut.EngagementID, "--json")
	if replayCode != exitOK {
		t.Fatalf("result --json exit=%d stderr=%s", replayCode, replayErr)
	}
	var got struct {
		EngagementID string            `json:"engagement_id"`
		ResponseText string            `json:"response_text"`
		Budget       *engage.AskBudget `json:"budget"`
	}
	if err := json.Unmarshal([]byte(replay), &got); err != nil {
		t.Fatalf("result --json is not a wire object: %v\n%s", err, replay)
	}
	if got.EngagementID != timedOut.EngagementID || got.ResponseText != "detached response" {
		t.Fatalf("result body/id = %+v", got)
	}
	if got.Budget == nil || got.Budget.Source != "stored_ticket" || got.Budget.Ticket == nil {
		t.Fatalf("result omitted recovered ask custody: %+v", got.Budget)
	}
	if got.Budget.Ticket.ID != timedOut.EngagementID || got.Budget.Ticket.Mode != timedOut.Budget.Decision.Mode ||
		got.Budget.Ticket.Limit != timedOut.Budget.Decision.Limit || got.Budget.Ticket.WindowSeconds != timedOut.Budget.Decision.WindowSeconds ||
		got.Budget.Ticket.CountBefore != timedOut.Budget.Decision.CountBefore || got.Budget.Ticket.CountAfter != timedOut.Budget.Decision.CountAfter {
		t.Fatalf("recovered ticket differs from timeout admission:\nticket=%+v\nadmission=%+v", got.Budget.Ticket, timedOut.Budget.Decision)
	}
}

func TestResultWait_RealBinaryReturnsAnswerOrTimeoutReceipt(t *testing.T) {
	t.Run("timeout receipt", func(t *testing.T) {
		h := newAskTimeoutEnv(t)
		h.holdWorkerExits(t)
		t.Cleanup(func() { _ = os.WriteFile(h.release, nil, 0o644) })

		askOut, askErr, askCode := h.run(t, "ask", "codex", "slow result", "--timeout=1s", "--json")
		if askCode != exitWaitTimeout {
			t.Fatalf("ask exit=%d stderr=%s", askCode, askErr)
		}
		var started askTimeoutOutput
		if err := json.Unmarshal([]byte(askOut), &started); err != nil {
			t.Fatalf("ask timeout JSON: %v\n%s", err, askOut)
		}

		out, stderr, code := h.run(t, "result", started.EngagementID, "--wait=1s", "--json")
		if code != exitWaitTimeout {
			t.Fatalf("result wait exit=%d stderr=%s", code, stderr)
		}
		var receipt askTimeoutOutput
		if err := json.Unmarshal([]byte(out), &receipt); err != nil {
			t.Fatalf("result timeout JSON: %v\n%s", err, out)
		}
		if receipt.Kind != "timeout" || !receipt.StillRunning || receipt.EngagementID != started.EngagementID || receipt.Timeout != "1s" ||
			len(receipt.Next) != 2 || receipt.NextCheckAfterSeconds < 0 || receipt.Hint == "" {
			t.Fatalf("result timeout receipt = %+v", receipt)
		}
		if !strings.Contains(stderr, " is still running after 1s") {
			t.Fatalf("result wait named the wrong command: %q", stderr)
		}

		h.releaseProvider(t)
		waitForDetachedTerminalState(t, h.registryRoot, started.EngagementID, registry.StateIdle, h.workerDoneDir)
	})

	t.Run("answer before deadline", func(t *testing.T) {
		h := newAskTimeoutEnv(t)
		h.holdWorkerExits(t)
		t.Cleanup(func() { _ = os.WriteFile(h.release, nil, 0o644) })

		askOut, askErr, askCode := h.run(t, "ask", "codex", "later result", "--timeout=1s", "--json")
		if askCode != exitWaitTimeout {
			t.Fatalf("ask exit=%d stderr=%s", askCode, askErr)
		}
		var started askTimeoutOutput
		if err := json.Unmarshal([]byte(askOut), &started); err != nil {
			t.Fatalf("ask timeout JSON: %v\n%s", err, askOut)
		}

		type resultRun struct {
			stdout, stderr string
			code           int
		}
		done := make(chan resultRun, 1)
		go func() {
			stdout, stderr, code := h.run(t, "result", started.EngagementID, "--wait", "5s", "--json")
			done <- resultRun{stdout, stderr, code}
		}()
		select {
		case early := <-done:
			t.Fatalf("result returned before the provider was released: %+v", early)
		case <-time.After(100 * time.Millisecond):
		}

		h.releaseProvider(t)
		got := <-done
		if got.code != exitOK {
			t.Fatalf("result wait exit=%d stderr=%s", got.code, got.stderr)
		}
		var answer struct {
			EngagementID string `json:"engagement_id"`
			ResponseText string `json:"response_text"`
		}
		if err := json.Unmarshal([]byte(got.stdout), &answer); err != nil {
			t.Fatalf("result answer JSON: %v\n%s", err, got.stdout)
		}
		if answer.EngagementID != started.EngagementID || answer.ResponseText != "detached response" {
			t.Fatalf("result wait answer = %+v", answer)
		}
		waitForDetachedTerminalState(t, h.registryRoot, started.EngagementID, registry.StateIdle, h.workerDoneDir)
	})
}

// A plan child's durable grant is already represented by result JSON's admission field. Its ticket
// is KindAskPlan rather than KindAsk, so asking the single-ask recovery path to interpret it would
// manufacture the unavailable-custody warning. The wait receipt likewise belongs to the turn
// currently in flight, not to the original admission after a nudge.
func TestResultWaitCustodyTargetsInFlightTurnAndSkipsPlanChild(t *testing.T) {
	plain := statusTestRow("eng_wait_turn", registry.StateInvoking)
	if got := resultWaitReceiptTurn(plain); got != 1 {
		t.Fatalf("fresh in-flight turn = %d, want 1", got)
	}
	plain.Turns = 1
	if got := resultWaitReceiptTurn(plain); got != 2 {
		t.Fatalf("nudge in-flight turn = %d, want 2", got)
	}

	parentID := "eng_wait_plan_parent"
	const childID = "eng_wait_plan_child"
	grant := resultAskPlanGrant(parentID, childID)
	child := statusTestRow(childID, registry.StateInvoking)
	child.AskPlanGrant = &grant
	child.AskPlanRole = "ask_0"
	child.ParentEngagementID = &parentID
	if got := resultAskBudget(t.TempDir(), childID, child, 1, true, nil); got.Include || got.Budget != nil || got.Warning != "" {
		t.Fatalf("plan child custody = %+v, want its existing plan admission without a synthetic budget warning", got)
	}
}

func TestResultWaitValidatesBeforePollingAndKeepsHireTimeoutReadable(t *testing.T) {
	t.Run("ask parent rejects incompatible flags before wait", func(t *testing.T) {
		root := t.TempDir()
		registryRoot := filepath.Join(root, "registry")
		row := statusTestRow("eng_wait_parent", registry.StateInvoking)
		row.ParentKind = "ask"
		row.AskPlanRole = "parent"
		row.FenceBasis = fence.BasisNoInvocation
		row.VoiceEngagementIDs = []string{"eng_wait_parent_child"}
		row.AskPlanGrant = &admissionrecord.PlanGrant{
			GrantVersion:  2,
			Kind:          admissionrecord.KindAskPlan,
			PlanID:        row.EngagementID,
			RequestSHA256: strings.Repeat("a", 64),
			AdmittedAt:    row.CreatedAt,
			Mode:          "enforced",
			Limit:         24,
			WindowSeconds: 3600,
			CountBefore:   0,
			CountAfter:    1,
			CountUnit:     admissionrecord.CountUnit,
			PoolScope:     admissionrecord.PoolScope,
			ChargedUnits:  1,
			Slots: []admissionrecord.Slot{{
				ID:   "eng_wait_parent_child",
				Role: "ask_0",
			}},
		}
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
		t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))

		saved := queryWaitStatus
		t.Cleanup(func() { queryWaitStatus = saved })
		queryWaitStatus = func(status.Options) (*status.Report, error) {
			t.Fatal("ask-parent argument error reached wait polling")
			return nil, nil
		}
		out, errout := withFakeStdio(t, root, "")
		if code := runResult([]string{"eng_wait_parent", "--wait=10m", "--raw"}, out, errout); code != exitUsage {
			t.Fatalf("exit=%d stderr=%q, want usage before waiting", code, readFile(t, errout.Name()))
		}
	})

	t.Run("hire timeout never reads ask custody", func(t *testing.T) {
		root := t.TempDir()
		registryRoot := filepath.Join(root, "registry")
		row := statusTestRow("eng_wait_hire", registry.StateInvoking)
		row.Verb = "hire"
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
		t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))

		saved := queryWaitStatus
		t.Cleanup(func() { queryWaitStatus = saved })
		queryWaitStatus = func(status.Options) (*status.Report, error) {
			if err := os.RemoveAll(registryRoot); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(registryRoot, []byte("not a registry directory"), 0o600); err != nil {
				t.Fatal(err)
			}
			return &status.Report{Snapshots: []status.Snapshot{{LeaseState: supervisor.StateInvoking}}}, nil
		}
		out, errout := withFakeStdio(t, root, "")
		if code := runResult([]string{"eng_wait_hire", "--wait=1ns", "--json"}, out, errout); code != exitWaitTimeout {
			t.Fatalf("hire timeout exit=%d stderr=%q stdout=%q, want timeout receipt", code, readFile(t, errout.Name()), readFile(t, out.Name()))
		}
		var receipt askTimeoutOutput
		if err := json.Unmarshal([]byte(readFile(t, out.Name())), &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.Budget != nil || receipt.EngagementID != "eng_wait_hire" {
			t.Fatalf("hire timeout receipt = %+v", receipt)
		}
	})

	t.Run("missing status snapshot is an error", func(t *testing.T) {
		saved := queryWaitStatus
		t.Cleanup(func() { queryWaitStatus = saved })
		queryWaitStatus = func(status.Options) (*status.Report, error) { return &status.Report{}, nil }
		if ready, _, err := awaitResult(t.TempDir(), t.TempDir(), "eng_gone", time.Second); err == nil || ready {
			t.Fatalf("awaitResult ready=%t err=%v, want missing snapshot error", ready, err)
		}
	})
}

func TestAskTimeout_FastSeatAnswersLikeSynchronousAsk(t *testing.T) {
	h := newAskTimeoutEnv(t)
	h.releaseProvider(t)

	stdout, stderr, code := h.run(t, "ask", "codex", "quick work", "--timeout", "30s")
	if code != exitOK {
		t.Fatalf("fast ask --timeout exit=%d, want 0; stderr=%s", code, stderr)
	}
	if stdout != "detached response\n" {
		t.Fatalf("fast ask --timeout stdout=%q, want the answer as a synchronous ask prints it", stdout)
	}
	if !strings.Contains(stderr, "codex success, turn 1") || !strings.Contains(stderr, "peer ask: read again: peer result dlg_") {
		t.Fatalf("fast ask --timeout stderr lacks the synchronous header/follow-up: %q", stderr)
	}
	id := engagementIDPattern.FindString(stderr)
	if id == "" {
		t.Fatalf("fast ask --timeout stderr names no engagement id: %q", stderr)
	}
	// `peer ask --timeout` shares peer wait's terminal-row and released-lease boundary. Also join
	// the detached worker before TempDir cleanup can race its final writes.
	waitForDetachedTerminalState(t, h.registryRoot, id, registry.StateIdle, h.workerDoneDir)
}

func TestAskTimeout_FlagValidation(t *testing.T) {
	// Every case must be refused before a seat is resolved. A launcher that
	// errors keeps a regressed parser from minting a real engagement and
	// re-exec'ing this test binary as a detached worker.
	saved := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = saved })
	resolveAskLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
		return nil, "", "", errors.New("fixture: flag validation reached seat resolution")
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"with-detach", []string{"codex", "brief", "--timeout", "1m", "--detach"}, "cannot be combined"},
		{"zero", []string{"codex", "brief", "--timeout=0s"}, "must be positive"},
		{"unparseable", []string{"codex", "brief", "--timeout", "soon"}, "invalid --timeout"},
		{"twice", []string{"codex", "brief", "--timeout", "1m", "--timeout", "2m"}, "only once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			out, err := os.Create(filepath.Join(dir, "out"))
			if err != nil {
				t.Fatal(err)
			}
			errout, err := os.Create(filepath.Join(dir, "err"))
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			defer errout.Close()
			if code := runAsk(tc.args, out, errout); code != exitUsage {
				t.Fatalf("exit=%d, want %d; stderr=%s", code, exitUsage, readFile(t, errout.Name()))
			}
			if got := readFile(t, errout.Name()); !strings.Contains(got, tc.want) {
				t.Fatalf("stderr %q lacks %q", got, tc.want)
			}
		})
	}
}
