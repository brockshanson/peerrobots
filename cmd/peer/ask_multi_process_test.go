package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type multiProcessLauncher struct {
	askJSONTestLauncher
	seat driver.SeatID
}

func (l *multiProcessLauncher) Seat() driver.SeatID { return l.seat }
func resolveMultiProcessLauncher(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
	return &multiProcessLauncher{seat: driver.SeatID(seat)}, model, effort, nil
}
func (l *multiProcessLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	marker := os.Getenv("PEER_TEST_MULTI_MARKERS")
	if err := os.WriteFile(filepath.Join(marker, string(l.seat)), []byte(e.EngagementID), 0600); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(os.Getenv("PEER_TEST_DETACH_RELEASE")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return nil, os.ErrDeadlineExceeded
		}
		time.Sleep(5 * time.Millisecond)
	}
	entries, err := os.ReadDir(filepath.Join(*e.Workdir, "attached"))
	if err != nil {
		return nil, err
	}
	var inputs []string
	for _, entry := range entries {
		b, err := os.ReadFile(filepath.Join(*e.Workdir, "attached", entry.Name()))
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, string(b))
	}
	return l.askJSONTestLauncher.Invoke(ctx, e, strings.Join(inputs, "|"))
}
func runMultiProcess(t *testing.T, h *askTimeoutEnv, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(h.bin, append([]string{"-test.run=^$", "--"}, args...)...)
	cmd.Dir = h.root
	cmd.Env = h.env
	var out, errout bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errout
	err := cmd.Run()
	code := 0
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			code = e.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	return out.String(), errout.String(), code
}
func TestAskMultiProcessTimeoutAttachmentsSurviveAndNoRecharge(t *testing.T) {
	h := newAskTimeoutEnv(t)
	h.holdWorkerExits(t)
	markers := filepath.Join(h.root, "markers")
	os.Mkdir(markers, 0700)
	source := filepath.Join(h.root, "input.txt")
	os.WriteFile(source, []byte("frozen source"), 0600)
	h.env = append(h.env, "PEER_TEST_WAVE_J_MULTI=1", "PEER_TEST_MULTI_MARKERS="+markers, "PEER_ASK_LIMIT=2", "PEER_ASK_TIMEOUT_CODEX=40ms", "PEER_ASK_TIMEOUT_GEMINI=80ms")
	started := time.Now()
	out, errout, code := runMultiProcess(t, h, "ask", "--seats=codex,gemini", "question", "--attach=input.txt", "--json")
	if code != exitWaitTimeout {
		t.Fatalf("timeout exit %d %s %s", code, out, errout)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("timeouts did not bound concurrent wait")
	}
	var children []askPanelVoice
	if decodeAskPanelInto([]byte(out), &children) != nil || len(children) != 2 || !children[0].StillRunning || !children[1].StillRunning {
		t.Fatalf("running outcomes %s", out)
	}
	heldChildren := make([]string, 0, len(children))
	for _, c := range children {
		heldChildren = append(heldChildren, c.EngagementID)
	}
	h.holdWorkerExitIDs(heldChildren...)
	os.Remove(source)
	deadline := time.Now().Add(3 * time.Second)
	for {
		entries, _ := os.ReadDir(markers)
		if len(entries) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("both workers did not start before release")
		}
		time.Sleep(5 * time.Millisecond)
	}
	saved, err := filepath.Glob(filepath.Join(h.registryRoot, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parent string
	for _, path := range saved {
		r, err := registry.LoadForReading(h.registryRoot, strings.TrimSuffix(filepath.Base(path), ".json"))
		if err != nil {
			t.Fatal(err)
		}
		if r.ParentKind == "ask" {
			parent = r.EngagementID
		}
	}
	stateBefore, err := os.ReadFile(filepath.Join(h.registryRoot, ".ask-admissions.state"))
	if err != nil {
		t.Fatal(err)
	}
	h.releaseProvider(t)
	deadline = time.Now().Add(5 * time.Second)
	for {
		out, errout, code = runMultiProcess(t, h, "result", parent, "--json")
		var observed []askPanelVoice
		if code == 0 && decodeAskPanelInto([]byte(out), &observed) == nil && len(observed) == 2 && !observed[0].StillRunning && !observed[1].StillRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("workers did not finish %d %s %s", code, out, errout)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if decodeAskPanelInto([]byte(out), &children) != nil || len(children) != 2 {
		t.Fatalf("result %s", out)
	}
	for _, c := range children {
		if voiceAnswer(c) == nil || *voiceAnswer(c) != "answer:frozen source" || !voiceDigestVerified(c) || len(c.Attachments) != 1 {
			t.Fatalf("durable copied input/result: %+v", c)
		}
	}
	replay := h.withoutWorkerExitTracking()
	for _, c := range children {
		_, _, replayCode := runMultiProcess(t, replay, "__ask-worker", c.EngagementID)
		if replayCode == 0 {
			t.Fatal("completed worker replay authorized another launch")
		}
	}
	stateAfter, _ := os.ReadFile(filepath.Join(h.registryRoot, ".ask-admissions.state"))
	if !bytes.Equal(stateBefore, stateAfter) {
		t.Fatal("worker replay/read charged admissions again")
	}
	p, err := registry.LoadForReading(h.registryRoot, parent)
	if err != nil || p.State != registry.StateIdle {
		t.Fatalf("parent completion %+v %v", p, err)
	}
	// Let both detached workers exit before t.TempDir's cleanup: the answers
	// are readable before each worker finishes writing, and under floor load
	// RemoveAll raced those writes ("directory not empty").
	for _, c := range children {
		waitForDetachedTerminalState(t, h.registryRoot, c.EngagementID, registry.StateIdle, h.workerDoneDir)
	}
}
