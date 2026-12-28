package event

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const subprocessEnv = "PEERROBOTS_EVENT_TEST_SUBPROCESS"

func TestMain(m *testing.M) {
	if os.Getenv(subprocessEnv) != "" {
		runSubprocess()
		return
	}
	os.Exit(m.Run())
}

// runSubprocess dispatches on PEERROBOTS_EVENT_TEST_SUBPROCESS so the parent
// test can re-exec this same test binary as N genuinely separate OS
// processes (the standard os/exec-on-os.Args[0] idiom) — required because
// the mechanism under test (per-Writer sequence counters, OS-level
// O_APPEND atomicity) is only exercised across real process boundaries, not
// goroutines sharing one Writer's mutex.
func runSubprocess() {
	dir := os.Getenv("PEERROBOTS_EVENT_TEST_DIR")
	runID := os.Getenv("PEERROBOTS_EVENT_TEST_RUNID")
	w, err := NewWriter(dir, "sess-concurrency", runID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "NewWriter: %v\n", err)
		os.Exit(1)
	}
	switch os.Getenv(subprocessEnv) {
	case "g1g2":
		for i := 0; i < 200; i++ {
			if _, err := w.Append("", EngagementStarted, "orchestrator", "orchestrator", map[string]interface{}{
				"verb": "ask", "seat": "codex", "driver_tier": "process", "fence": map[string]interface{}{}, "brief_sha256": "0",
			}); err != nil {
				fmt.Fprintf(os.Stderr, "Append: %v\n", err)
				os.Exit(1)
			}
		}
	case "g3":
		fillByte := os.Getenv("PEERROBOTS_EVENT_TEST_FILLBYTE")[0]
		payload := strings.Repeat(string(fillByte), 64*1024+1)
		for i := 0; i < 50; i++ {
			if _, err := w.Append("", EngagementStarted, "orchestrator", "orchestrator", map[string]interface{}{
				"verb": "ask", "seat": "codex", "driver_tier": "process", "fence": map[string]interface{}{}, "brief_sha256": "0",
				"payload": payload,
			}); err != nil {
				fmt.Fprintf(os.Stderr, "Append: %v\n", err)
				os.Exit(1)
			}
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown subprocess mode %q\n", os.Getenv(subprocessEnv))
		os.Exit(1)
	}
	os.Exit(0)
}

func startSubprocess(t *testing.T, mode, dir, runID, fillByte string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestMain")
	env := append(os.Environ(),
		subprocessEnv+"="+mode,
		"PEERROBOTS_EVENT_TEST_DIR="+dir,
		"PEERROBOTS_EVENT_TEST_RUNID="+runID,
	)
	if fillByte != "" {
		env = append(env, "PEERROBOTS_EVENT_TEST_FILLBYTE="+fillByte)
	}
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("subprocess (%s) failed to start: %v", mode, err)
	}
	t.Cleanup(func() {
		if out.Len() > 0 && cmd.ProcessState != nil && !cmd.ProcessState.Success() {
			t.Logf("subprocess (%s) output:\n%s", mode, out.String())
		}
	})
	return cmd
}

func spawnConcurrent(t *testing.T, mode, dir, runID string, fillBytes []byte) {
	t.Helper()
	cmds := make([]*exec.Cmd, len(fillBytes))
	for i, fb := range fillBytes {
		fillByte := ""
		if fb != 0 {
			fillByte = string(fb)
		}
		cmds[i] = startSubprocess(t, mode, dir, runID, fillByte)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("subprocess %d (%s) failed: %v", i, mode, err)
		}
	}
}

type decodedLine struct {
	WriterID       string
	SequenceNumber int
	Data           map[string]interface{}
}

func readLines(t *testing.T, path string) []decodedLine {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	var lines []decodedLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), ReaderMaxLineBytes)
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("bad json line: %v\nline: %.200s", err, sc.Text())
		}
		lines = append(lines, decodedLine{WriterID: ev.WriterID, SequenceNumber: ev.SequenceNumber, Data: ev.Data})
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return lines
}

func TestWriterConcurrency_UniquePairsAndPerWriterMonotonicity(t *testing.T) {
	dir := t.TempDir()
	runID := "run-g1g2-shared"
	const n = 4
	const perWriter = 200

	spawnConcurrent(t, "g1g2", dir, runID, make([]byte, n))

	lines := readLines(t, dir+"/events.jsonl")

	if len(lines) != n*perWriter {
		t.Fatalf("line count = %d, want %d", len(lines), n*perWriter)
	}
	pairs := make(map[string]bool, len(lines))
	byWriter := map[string][]int{}
	for _, l := range lines {
		if l.WriterID == "" {
			t.Fatal("event has empty writer_id")
		}
		key := l.WriterID + "#" + fmt.Sprint(l.SequenceNumber)
		if pairs[key] {
			t.Fatalf("duplicate (writer_id, sequence_number) pair: %s", key)
		}
		pairs[key] = true
		byWriter[l.WriterID] = append(byWriter[l.WriterID], l.SequenceNumber)
	}
	if len(pairs) != n*perWriter {
		t.Fatalf("unique pair count = %d, want %d", len(pairs), n*perWriter)
	}

	if len(byWriter) != n {
		t.Fatalf("distinct writer_id count = %d, want %d", len(byWriter), n)
	}
	for wid, seqs := range byWriter {
		if len(seqs) != perWriter {
			t.Fatalf("writer %s emitted %d events, want %d", wid, len(seqs), perWriter)
		}
		seen := make(map[int]bool, perWriter)
		for _, s := range seqs {
			seen[s] = true
		}
		for i := 1; i <= perWriter; i++ {
			if !seen[i] {
				t.Fatalf("writer %s missing sequence_number %d", wid, i)
			}
		}
		if len(seen) != perWriter {
			t.Fatalf("writer %s has %d distinct sequence numbers, want exactly %d (repeats present)", wid, len(seen), perWriter)
		}
	}
}

func TestWriterConcurrency_LongLineNonInterleaving(t *testing.T) {
	dir := t.TempDir()
	runID := "run-g3-shared"
	fillBytes := []byte{'A', 'B', 'C', 'D'}
	const perWriter = 50

	spawnConcurrent(t, "g3", dir, runID, fillBytes)

	lines := readLines(t, dir+"/events.jsonl")
	if len(lines) != len(fillBytes)*perWriter {
		t.Fatalf("line count = %d, want %d", len(lines), len(fillBytes)*perWriter)
	}
	for i, l := range lines {
		payload, ok := l.Data["payload"].(string)
		if !ok {
			t.Fatalf("line %d: data.payload missing or not a string (data=%v)", i, l.Data)
		}
		if len(payload) != 64*1024+1 {
			t.Fatalf("line %d: payload length = %d, want %d", i, len(payload), 64*1024+1)
		}
		first := payload[0]
		for j := 1; j < len(payload); j++ {
			if payload[j] != first {
				t.Fatalf("line %d: payload is not homogeneous — byte %d = %q, want %q (interleaving detected)", i, j, payload[j], first)
			}
		}
	}
}

func TestWriterConcurrency_MaxLineBytesCapIsHonouredAndSelfDescribing(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWriter(dir, "sess-g4", "run-g4")
	if err != nil {
		t.Fatal(err)
	}
	oversized := strings.Repeat("x", 2*1024*1024)
	ev, err := w.Append("", EngagementStarted, "orchestrator", "orchestrator", map[string]interface{}{
		"verb": "ask", "seat": "codex", "driver_tier": "process", "fence": map[string]interface{}{}, "brief_sha256": "0",
		"payload": oversized,
	})
	if err != nil {
		t.Fatalf("Append: %v", err)
	}

	line, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if len(line) >= 1024*1024 {
		t.Fatalf("resulting line is %d bytes, want < 1 MiB", len(line))
	}

	truncated, ok := ev.Data["truncated"].(bool)
	if !ok || !truncated {
		t.Fatalf("Data[\"truncated\"] = %v, want true", ev.Data["truncated"])
	}
	origBytes, ok := ev.Data["original_bytes"].(int)
	if !ok {
		if f, isFloat := ev.Data["original_bytes"].(float64); isFloat {
			origBytes = int(f)
			ok = true
		}
	}
	if !ok || origBytes < 2*1024*1024 {
		t.Fatalf("Data[\"original_bytes\"] = %v, want >= %d", ev.Data["original_bytes"], 2*1024*1024)
	}

	onDisk := readLines(t, dir+"/events.jsonl")
	if len(onDisk) != 1 {
		t.Fatalf("on-disk line count = %d, want 1", len(onDisk))
	}
	if td, ok := onDisk[0].Data["truncated"].(bool); !ok || !td {
		t.Fatalf("on-disk Data[\"truncated\"] = %v, want true", onDisk[0].Data["truncated"])
	}
}

// FIRST call reports fewer bytes written than given AND returns an error
// (mirroring internal/poll.FD.Write's short-write-then-error path). Every
// subsequent call succeeds normally — modelling that the guard's follow-up
// '\n' write is a distinct, later syscall that a transient condition (e.g.
// one moment of ENOSPC that clears) need not also fail.
type shortWriteThenFail struct {
	calls  int
	budget int
	buf    bytes.Buffer
}

func (s *shortWriteThenFail) Write(p []byte) (int, error) {
	s.calls++
	if s.calls == 1 {
		n := s.budget
		if n > len(p) {
			n = len(p)
		}
		s.buf.Write(p[:n])
		if n < len(p) {
			return n, errors.New("shortWriteThenFail: simulated short write")
		}
		return n, nil
	}
	s.buf.Write(p)
	return len(p), nil
}

func TestWriterConcurrency_TornTailGuard(t *testing.T) {
	sink := &shortWriteThenFail{budget: 100}
	line := []byte(strings.Repeat("z", 500) + "\n")

	err := writeLine(sink, line)
	if err == nil {
		t.Fatal("writeLine: expected an error from a short write, got nil")
	}

	got := sink.buf.Bytes()
	if len(got) == 0 {
		t.Fatal("writeLine: sink received nothing — the partial record is absent, not framed")
	}
	if got[len(got)-1] != '\n' {
		t.Fatalf("writeLine: sink's last byte = %q, want '\\n' — the partial record was not newline-terminated", got[len(got)-1])
	}
	if len(got) <= 100 {
		t.Fatalf("writeLine: sink has %d bytes, want > 100 (the 100-byte short write plus the guard newline)", len(got))
	}
}
