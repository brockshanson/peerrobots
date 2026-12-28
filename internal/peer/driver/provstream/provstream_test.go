package provstream

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

type fakeEmitter struct {
	mu      sync.Mutex
	emitted []pevent.EventType
	block   <-chan struct{}
}

func (f *fakeEmitter) Emit(engagementID string, t pevent.EventType, data map[string]interface{}, metrics map[string]interface{}) error {
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	f.emitted = append(f.emitted, t)
	f.mu.Unlock()
	return nil
}

func (f *fakeEmitter) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.emitted)
}

type lineMapper struct{}

func (lineMapper) Map(line []byte) MapResult {
	s := string(line)
	switch {
	case s == "bad":
		return MapResult{Kind: MatchUnparseable}
	case strings.HasPrefix(s, "unmatched:"):
		return MapResult{Kind: MatchUnmatched, TypeKey: strings.TrimPrefix(s, "unmatched:")}
	case strings.HasPrefix(s, "skip:"):
		return MapResult{Kind: MatchSkipped, TypeKey: strings.TrimPrefix(s, "skip:")}
	case strings.HasPrefix(s, "ok"):
		return MapResult{
			Kind:       MatchOK,
			PairOpened: true,
			PairClosed: true,
			Emissions:  []Emission{{Type: pevent.EngagementCaptured, Data: map[string]interface{}{"n": s}}},
		}
	default:
		return MapResult{Kind: MatchUnparseable}
	}
}

func drainTap(t *Tap, lines []string) {
	for _, l := range lines {
		for !t.Line([]byte(l)) {
			time.Sleep(time.Millisecond)
		}
	}
}

func TestG3_CoverageArithmetic(t *testing.T) {
	tap := New(context.Background(), lineMapper{}, &fakeEmitter{}, "eng_test", "test", StallConfig{})
	lines := []string{"ok1", "ok2", "unmatched:foo", "unmatched:foo", "skip:bar", "bad"}
	drainTap(tap, lines)
	tap.Close()
	cov := tap.Coverage()

	if cov.LinesSeen != len(lines) {
		t.Fatalf("LinesSeen = %d, want %d", cov.LinesSeen, len(lines))
	}
	unparseable := cov.LinesSeen - cov.LinesDecoded
	if unparseable != 1 {
		t.Fatalf("computed unparseable = %d, want 1 (the \"bad\" line)", unparseable)
	}
	sumUnmatched, sumSkipped := 0, 0
	for _, v := range cov.UnmatchedByType {
		sumUnmatched += v
	}
	for _, v := range cov.SkippedByPolicy {
		sumSkipped += v
	}
	if got, want := cov.LinesDecoded, cov.Matched+sumUnmatched+sumSkipped; got != want {
		t.Fatalf("LinesDecoded = %d, but matched+unmatched+skipped = %d", got, want)
	}
	if cov.UnmatchedByType["foo"] != 2 {
		t.Fatalf("UnmatchedByType[foo] = %d, want 2", cov.UnmatchedByType["foo"])
	}
	if cov.PairsOpened != 2 || cov.PairsClosed != 2 {
		t.Fatalf("pairs_opened/closed = %d/%d, want 2/2", cov.PairsOpened, cov.PairsClosed)
	}

	brokenCov := cov
	brokenCov.UnmatchedByType = map[string]int{}
	brokenSum := 0
	for _, v := range brokenCov.UnmatchedByType {
		brokenSum += v
	}
	if got, want := brokenCov.LinesDecoded, brokenCov.Matched+brokenSum+sumSkipped; got == want {
		t.Fatalf("mutation check failed to detect the deleted unmatched-counting branch: arithmetic still closed (%d == %d)", got, want)
	}
}

func TestG4_ScannerBuffer_LinesAfterGiantLineStillDecoded(t *testing.T) {
	giant := strings.Repeat("x", 2*1024*1024)
	if len(giant) < 1024*1024 {
		t.Fatalf("test fixture bug: giant line is not actually >1MB (%d bytes)", len(giant))
	}
	stream := "ok1\n" + giant + "\nok2\nok3\n"

	tap := New(context.Background(), lineMapper{}, &fakeEmitter{}, "eng_test", "test", StallConfig{})
	captured, err := CopyAndTap(strings.NewReader(stream), tap)
	if err != nil {
		t.Fatalf("CopyAndTap: %v", err)
	}
	tap.Close()
	cov := tap.Coverage()

	if len(captured) != len(stream) {
		t.Fatalf("captured %d bytes, want %d — capture must be unconditional (P5)", len(captured), len(stream))
	}
	if cov.LinesSeen != 4 {
		t.Fatalf("LinesSeen = %d, want 4 (ok1, giant, ok2, ok3) — a line after the giant one was lost", cov.LinesSeen)
	}
	if cov.Matched != 3 {
		t.Fatalf("Matched = %d, want 3 (ok1, ok2, ok3 all decoded despite the giant line between them)", cov.Matched)
	}
}

func TestG4b_EmittedDataSizeCeiling_OversizeDropped(t *testing.T) {
	emitter := &fakeEmitter{}
	tap := New(context.Background(), constMapper{oversized: true}, emitter, "eng_test", "test", StallConfig{})
	tap.Line([]byte("anything"))
	tap.Close()
	cov := tap.Coverage()

	if emitter.count() != 0 {
		t.Fatalf("emitted %d events, want 0 — an oversize data object must never reach the emitter", emitter.count())
	}
	if cov.DroppedOversize != 1 {
		t.Fatalf("DroppedOversize = %d, want 1", cov.DroppedOversize)
	}

	emitter2 := &fakeEmitter{}
	tap2 := New(context.Background(), constMapper{oversized: false}, emitter2, "eng_test", "test", StallConfig{})
	tap2.Line([]byte("anything"))
	tap2.Close()
	if emitter2.count() != 1 {
		t.Fatalf("mutation check: an under-ceiling payload should have been emitted, got %d events", emitter2.count())
	}
	if tap2.Coverage().DroppedOversize != 0 {
		t.Fatalf("mutation check: DroppedOversize should be 0 for an under-ceiling payload, got %d", tap2.Coverage().DroppedOversize)
	}
}

type constMapper struct{ oversized bool }

func (m constMapper) Map(line []byte) MapResult {
	size := 100
	if m.oversized {
		size = MaxDataBytes + 1024
	}
	return MapResult{Kind: MatchOK, Emissions: []Emission{{
		Type: pevent.EngagementCaptured,
		Data: map[string]interface{}{"blob": strings.Repeat("a", size)},
	}}}
}

func TestG4c_CoverageSummaryBounded(t *testing.T) {
	tap := New(context.Background(), lineMapper{}, &fakeEmitter{}, "eng_test", "test", StallConfig{})
	var lines []string
	for i := 0; i < 500; i++ {
		lines = append(lines, fmt.Sprintf("unmatched:type%d", i))
	}
	drainTap(tap, lines)
	tap.Close()
	cov := tap.Coverage()

	if len(cov.UnmatchedByType) > MaxCoverageKeys+1 {
		t.Fatalf("UnmatchedByType has %d keys, want <= %d (%d cap + __other)", len(cov.UnmatchedByType), MaxCoverageKeys+1, MaxCoverageKeys)
	}
	sum := 0
	for _, v := range cov.UnmatchedByType {
		sum += v
	}
	if sum != 500 {
		t.Fatalf("sum of UnmatchedByType = %d, want 500 — overflow must still be counted, just bucketed", sum)
	}
	if cov.UnmatchedByType["__other"] == 0 {
		t.Fatalf("__other bucket is empty; overflow beyond %d keys should have landed there", MaxCoverageKeys)
	}

	uncapped := map[string]int{}
	for i := 0; i < 500; i++ {
		uncapped[fmt.Sprintf("type%d", i)]++
	}
	if len(uncapped) <= MaxCoverageKeys+1 {
		t.Fatalf("mutation check setup bug: uncapped map should have >%d keys, got %d", MaxCoverageKeys+1, len(uncapped))
	}
}

func TestG5_NoBackpressure_SinkNeverBlocksTheReader(t *testing.T) {
	block := make(chan struct{})
	emitter := &fakeEmitter{block: block}
	tap := New(context.Background(), lineMapper{}, emitter, "eng_test", "test", StallConfig{})

	var b strings.Builder
	for i := 0; i < 10000; i++ {
		b.WriteString("ok\n")
	}
	stream := b.String()

	done := make(chan struct{})
	var captured []byte
	var err error
	go func() {
		captured, err = CopyAndTap(strings.NewReader(stream), tap)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("CopyAndTap did not complete within 5s — the reader blocked on a stuck sink (P7 violation)")
	}
	if err != nil {
		t.Fatalf("CopyAndTap: %v", err)
	}
	if len(captured) != len(stream) {
		t.Fatalf("captured %d bytes, want %d — capture must be intact even under total backpressure", len(captured), len(stream))
	}
	// Deliberately do NOT call tap.Close() here: the drain goroutine is
	// permanently stuck inside the one Emit call it already dequeued
	// (block never closes), so waiting for it to finish would hang this
	// test forever — that is a fact about THIS test's fixture, not a
	// defect in Tap.Close (a real emitter always returns). Coverage() is
	// mutex-guarded and safe to read without Close.
	if tap.Coverage().DroppedBackpressure == 0 {
		t.Fatal("DroppedBackpressure == 0 — with a permanently blocked sink and a bounded queue, some lines must have been dropped")
	}
	close(block)
}

func TestG6_WarnNeverKill(t *testing.T) {
	emitter := &fakeEmitter{}
	tap := New(context.Background(), lineMapper{}, emitter, "eng_test", "test",
		StallConfig{Timeout: 30 * time.Millisecond, CheckInterval: 10 * time.Millisecond})
	tap.Started(4242)

	silent := func() int {
		emitter.mu.Lock()
		defer emitter.mu.Unlock()
		n := 0
		for _, t := range emitter.emitted {
			if t == pevent.TelemetrySilent {
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(10 * time.Second); silent() < 2 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	tap.Close()

	if warnCount := silent(); warnCount < 2 {
		t.Fatalf("telemetry_silent count = %d, want >= 2 (re-warn per interval)", warnCount)
	}
}

func TestG6_ZeroTimeoutDisables(t *testing.T) {
	emitter := &fakeEmitter{}
	tap := New(context.Background(), lineMapper{}, emitter, "eng_test", "test", StallConfig{Timeout: 0})
	tap.Started(1)
	time.Sleep(50 * time.Millisecond)
	tap.Close()
	if emitter.count() != 0 {
		t.Fatalf("Timeout: 0 should disable stall detection entirely, got %d emitted events", emitter.count())
	}
}

func TestG7_PidProvenance(t *testing.T) {
	tap := &Tap{
		mapper:   lineMapper{},
		emitter:  &recordingEmitter{ch: make(chan Emission, 8)},
		lineCh:   make(chan []byte, 1),
		stopCh:   make(chan struct{}),
		cov:      Coverage{UnmatchedByType: map[string]int{}, SkippedByPolicy: map[string]int{}},
		stallCfg: StallConfig{Timeout: 10 * time.Millisecond, CheckInterval: 5 * time.Millisecond},
	}
	rec := tap.emitter.(*recordingEmitter)
	tap.Started(99999)
	time.Sleep(15 * time.Millisecond)
	tap.checkStall()

	select {
	case em := <-rec.ch:
		pid, ok := em.Data["cli_pid"].(int)
		if !ok || pid != 99999 {
			t.Fatalf("cli_pid = %v, want 99999", em.Data["cli_pid"])
		}
	default:
		t.Fatal("checkStall did not emit a telemetry_silent")
	}
}

type recordingEmitter struct {
	ch chan Emission
}

func (r *recordingEmitter) Emit(engagementID string, t pevent.EventType, data map[string]interface{}, metrics map[string]interface{}) error {
	r.ch <- Emission{Type: t, Data: data, Metrics: metrics}
	return nil
}

func TestNilTap_EveryMethodIsANoOp(t *testing.T) {
	var tap *Tap
	tap.Started(1)
	if tap.Line([]byte("x")) {
		t.Fatal("nil tap accepted a line")
	}
	tap.RecordScannerError(fmt.Errorf("x"))
	tap.Close()
	cov := tap.Coverage()
	if cov.LinesSeen != 0 {
		t.Fatalf("nil tap Coverage() should be the zero value, got LinesSeen=%d", cov.LinesSeen)
	}
}
