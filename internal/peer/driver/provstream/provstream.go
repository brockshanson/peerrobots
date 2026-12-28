// Package provstream is the provider-agnostic half of mid-run driver
// telemetry. It owns exactly the pieces that have no knowledge of codex or
// gemini's wire shapes: a bounded, non-blocking line queue (the scanner
// must never block the provider), the coverage counters (count, never
// silently drop), the emitted-event size ceiling, and the stall-detection
// goroutine (warn, never kill). The two mappers (codex/telemetry.go,
// gemini/telemetry.go) stay in their own packages and import this one;
// this package imports neither.
package provstream

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

// DefaultStallTimeoutSeconds is the documented default: keep 120.
const DefaultStallTimeoutSeconds = 120

// ResolveStallTimeout reads PEER_STALL_TIMEOUT via the caller's injected
// getenv (both codex.Config and gemini.Config already have one, matching
// their existing testability pattern). "0" disables stall detection
// entirely (StallConfig.Timeout == 0 ⇒ New starts no stall goroutine); an
// empty or unparseable value falls back to DefaultStallTimeoutSeconds.
func ResolveStallTimeout(getenv func(string) string) time.Duration {
	if getenv == nil {
		return DefaultStallTimeoutSeconds * time.Second
	}
	raw := getenv("PEER_STALL_TIMEOUT")
	if raw == "" {
		return DefaultStallTimeoutSeconds * time.Second
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return DefaultStallTimeoutSeconds * time.Second
	}
	return time.Duration(n) * time.Second
}

// MaxDataBytes is the hard per-event ceiling this package enforces on its
// own emitted `data` objects: 8x under event.MaxLineBytes (512 KiB) and
// 16x under the consumer's 1 MiB scanner token
// (internal/peer/event/watch/watcher.go), so this package never reaches
// either edge in normal operation.
const MaxDataBytes = 64 * 1024

// MaxQueueDepth is the bounded channel size for the line queue. A guess,
// made observable via DroppedBackpressure rather than tuned blind.
const MaxQueueDepth = 1024

// MaxCoverageKeys caps unmatched_by_type / skipped_by_policy at this many
// distinct keys before overflow accumulates into "__other" — a hostile or
// malformed provider type token must not be able to inflate the coverage
// summary itself.
const MaxCoverageKeys = 32

// Emitter is the one seam this package uses to reach the event log. This
// package never constructs event.Event structs directly — it calls Emit,
// which callers satisfy with a thin adapter over *pevent.Writer.
//
// metrics reaches the schema's top-level `metrics` slot — it is a separate
// parameter, not a data key, because the schema keeps the two objects
// distinct (event.v2.json:122 vs :138). nil is the common case: most
// emitted types (tool_use_pre/post, telemetry_silent) carry no per-step
// provider metrics at all.
type Emitter interface {
	Emit(engagementID string, t pevent.EventType, data map[string]interface{}, metrics map[string]interface{}) error
}

// MatchKind classifies what a Mapper did with one decoded line.
type MatchKind int

const (
	// MatchOK: the line mapped to zero or more emittable events.
	MatchOK MatchKind = iota
	// MatchUnmatched: the line's type/shape has no mapping — counted,
	// never silently dropped.
	MatchUnmatched
	// MatchSkipped: the line's type is recognised and deliberately not
	// emitted (e.g. a chunked text_delta) — distinguished from Unmatched so
	// a future change can see the volume it would be taking on.
	MatchSkipped
	// MatchUnparseable: the line was not valid JSON, or had no recognisable
	// envelope at all. Counted in LinesSeen but not LinesDecoded.
	MatchUnparseable
)

// Emission is one event a Mapper wants written to the stream.
type Emission struct {
	Type pevent.EventType
	Data map[string]interface{}
	// Metrics carries per-step provider metrics through to the schema's
	// top-level `metrics` slot — never nested into Data. nil when the step
	// reported none. ABSENT vs ZERO is a Mapper responsibility: this field
	// only carries whatever the Mapper already decided to report — never
	// backfill an absent key with 0, never strip a reported 0.
	Metrics map[string]interface{}
}

// MapResult is what a Mapper returns for one line.
type MapResult struct {
	Emissions []Emission
	Kind      MatchKind
	// TypeKey names the provider's own type token, used as the
	// unmatched_by_type / skipped_by_policy bucket key. Ignored for
	// MatchOK/MatchUnparseable.
	TypeKey string
	// PairOpened / PairClosed let a stateful pre/post mapper (codex,
	// gemini) report the pairs_opened/pairs_closed invariant without this
	// package knowing what a "pair" means to either provider.
	PairOpened bool
	PairClosed bool
	// Explicit positive multiplicities take precedence over the corresponding
	// legacy boolean. Zero falls back to that boolean; negative counts are
	// invalid and ignored. This preserves older one-pair-per-record mappers.
	PairsOpened int
	PairsClosed int
}

// Mapper is implemented per-provider (codex/telemetry.go,
// gemini/telemetry.go), each a stateful decoder over its own verified wire
// shape. Map is called once per line, in order, from Tap's single drain
// goroutine — so a Mapper's internal pending-pair state needs no locking of
// its own.
type Mapper interface {
	Map(line []byte) MapResult
}

// Coverage is the per-run parse-coverage summary, which lands inside
// engagement_captured.data as "parse_coverage". Bounded by construction:
// every value is an integer or a short string, no captured provider text
// ever enters it.
type Coverage struct {
	LinesSeen           int            `json:"lines_seen"`
	LinesDecoded        int            `json:"lines_decoded"`
	EventsEmitted       int            `json:"events_emitted"`
	Matched             int            `json:"matched"`
	UnmatchedByType     map[string]int `json:"unmatched_by_type"`
	SkippedByPolicy     map[string]int `json:"skipped_by_policy"`
	DroppedBackpressure int            `json:"dropped_backpressure"`
	DroppedOversize     int            `json:"dropped_oversize"`
	PairsOpened         int            `json:"pairs_opened"`
	PairsClosed         int            `json:"pairs_closed"`
	ScannerError        string         `json:"scanner_error,omitempty"`
}

// ToMap renders Coverage as the plain map[string]interface{} engage/ask.go
// merges into engagement_captured's data payload under "parse_coverage".
func (c Coverage) ToMap() map[string]interface{} {
	return map[string]interface{}{
		"lines_seen":           c.LinesSeen,
		"lines_decoded":        c.LinesDecoded,
		"events_emitted":       c.EventsEmitted,
		"matched":              c.Matched,
		"unmatched_by_type":    c.UnmatchedByType,
		"skipped_by_policy":    c.SkippedByPolicy,
		"dropped_backpressure": c.DroppedBackpressure,
		"dropped_oversize":     c.DroppedOversize,
		"pairs_opened":         c.PairsOpened,
		"pairs_closed":         c.PairsClosed,
		"scanner_error":        c.ScannerError,
	}
}

// cappedInc increments m[key], routing overflow beyond MaxCoverageKeys
// distinct keys into "__other" so the map itself cannot be inflated by a
// hostile or malformed provider type token. key is first truncated to 64
// bytes and restricted to [A-Za-z0-9._-].
func cappedInc(m map[string]int, key string) {
	key = sanitizeKey(key)
	if _, exists := m[key]; !exists && len(m) >= MaxCoverageKeys {
		key = "__other"
	}
	m[key]++
}

func sanitizeKey(key string) string {
	if len(key) > 64 {
		key = key[:64]
	}
	out := make([]byte, 0, len(key))
	for i := 0; i < len(key); i++ {
		c := key[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			out = append(out, c)
		default:
			out = append(out, '_')
		}
	}
	if len(out) == 0 {
		return "__other"
	}
	return string(out)
}

// Tap is the runner-owned, non-blocking sink Runner.Run feeds one line at
// a time. nil-safe throughout: every method on a nil *Tap is a no-op, so
// "tap == nil" is a legitimate, fully supported mode everywhere this
// package is used.
type Tap struct {
	mu       sync.Mutex
	cov      Coverage
	mapper   Mapper
	emitter  Emitter
	engID    string
	agentID  string
	lineCh   chan []byte
	drainWG  sync.WaitGroup
	pid      int
	pidSet   bool
	stallCfg StallConfig
	stallWG  sync.WaitGroup
	stopCh   chan struct{}
	lastOK   time.Time
	lastRaw  time.Time
	rawSeen  bool
	// rawAfterDecoded says whether a raw line arrived after the last decoded
	// event (or after Started, when nothing has decoded yet). It is kept as
	// its own flag rather than read off lastRaw.After(lastOK) because two
	// time.Now() calls in the same clock tick compare equal, and on windows
	// the monotonic clock ticks coarsely enough that a raw line right after
	// Started shares its timestamp: the timestamp comparison then said "no
	// raw output" for a stream that had plainly written some.
	rawAfterDecoded bool
	firstOutput     func(time.Time)
	firstOutputOnce sync.Once
	firstOutputWG   sync.WaitGroup
	warnN           int
}

// StallConfig configures Tap's stall-warning goroutine.
type StallConfig struct {
	// Timeout is PEER_STALL_TIMEOUT; 0 disables stall detection entirely.
	Timeout time.Duration
	// CheckInterval overrides min(10s, Timeout/4) when non-zero (test hook).
	CheckInterval time.Duration
}

func (s StallConfig) interval() time.Duration {
	if s.CheckInterval > 0 {
		return s.CheckInterval
	}
	iv := s.Timeout / 4
	if iv <= 0 || iv > 10*time.Second {
		iv = 10 * time.Second
	}
	return iv
}

// New builds a Tap. mapper/emitter/engagementID/agentID are the per-run
// wiring; ctx bounds the stall goroutine's lifetime (cancelled ⇒ stops).
func New(ctx context.Context, mapper Mapper, emitter Emitter, engagementID, agentID string, stall StallConfig) *Tap {
	t := &Tap{
		mapper:   mapper,
		emitter:  emitter,
		engID:    engagementID,
		agentID:  agentID,
		lineCh:   make(chan []byte, MaxQueueDepth),
		stallCfg: stall,
		stopCh:   make(chan struct{}),
		cov: Coverage{
			UnmatchedByType: map[string]int{},
			SkippedByPolicy: map[string]int{},
		},
	}
	t.drainWG.Add(1)
	go t.drain()
	if stall.Timeout > 0 {
		t.stallWG.Add(1)
		go t.stallLoop(ctx)
	}
	return t
}

// Started records the provider process's pid: the ONLY place this pid
// can come from is the runner, which owns cmd.Process. Also seeds the
// stall timer's clock, so a slow-starting process is not immediately
// reported stalled.
func (t *Tap) Started(pid int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.pid = pid
	t.pidSet = true
	now := time.Now()
	t.lastOK = now
	t.lastRaw = now
	t.rawAfterDecoded = false
	t.mu.Unlock()
}

// SetFirstOutputCallback installs the engagement supervisor's observation
// sink. NoteRaw invokes it once, off the provider-copy loop, and Close joins
// it so a prompt final line cannot race lease teardown.
func (t *Tap) SetFirstOutputCallback(cb func(time.Time)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.firstOutput = cb
	t.mu.Unlock()
}

// Line hands one complete line (no trailing newline) to the tap. Never
// blocks (P7): a full queue drops and counts. Returns whether the line was
// accepted (test hook / G5).
func (t *Tap) Line(line []byte) bool {
	if t == nil {
		return false
	}
	t.NoteRaw(len(line))
	select {
	case t.lineCh <- line:
		return true
	default:
		t.mu.Lock()
		t.cov.DroppedBackpressure++
		t.mu.Unlock()
		return false
	}
}

// NoteRaw records that n raw bytes were observed on the provider's stdout,
// independent of whether they decode into anything. Line calls it for
// every line it is handed — including lines the mapper will later
// classify MatchUnparseable, which a naive stall signal would otherwise
// report as "no output". CopyAndTap calls it directly for an oversized
// line, which never reaches Line at all: bytes arrived, and a signal that
// says otherwise would be the defect this guards against.
//
// Deliberately NOT called from RecordScannerError, which also fires on an
// emitter write failure — that is our own telemetry misbehaving, not the
// provider producing output.
func (t *Tap) NoteRaw(n int) {
	if t == nil || n <= 0 {
		return
	}
	now := time.Now()
	t.mu.Lock()
	t.lastRaw = now
	t.rawSeen = true
	t.rawAfterDecoded = true
	firstOutput := t.firstOutput
	t.mu.Unlock()
	if firstOutput != nil {
		t.firstOutputOnce.Do(func() {
			t.firstOutputWG.Add(1)
			go func() {
				defer t.firstOutputWG.Done()
				firstOutput(now)
			}()
		})
	}
}

// RecordScannerError records a decoder-abort condition (e.g. a line past
// the runner's explicit size limit) as a VISIBLE fact in the coverage
// summary rather than a silent truncation (P8's "silent" half — D-7c).
func (t *Tap) RecordScannerError(err error) {
	if t == nil || err == nil {
		return
	}
	t.mu.Lock()
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	t.cov.ScannerError = msg
	t.mu.Unlock()
}

// Close stops the drain and stall goroutines and waits for them to exit.
// Safe to call once, after the runner's copy loop has finished feeding
// lines (i.e. after cmd.Wait()) so every queued line still gets processed.
func (t *Tap) Close() {
	if t == nil {
		return
	}
	close(t.lineCh)
	t.drainWG.Wait()
	t.firstOutputWG.Wait()
	close(t.stopCh)
	t.stallWG.Wait()
}

// Coverage returns a snapshot of the parse-coverage summary. Call after
// Close so every queued line has been drained.
func (t *Tap) Coverage() Coverage {
	if t == nil {
		return Coverage{UnmatchedByType: map[string]int{}, SkippedByPolicy: map[string]int{}}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	cp := t.cov
	cp.UnmatchedByType = cloneMap(t.cov.UnmatchedByType)
	cp.SkippedByPolicy = cloneMap(t.cov.SkippedByPolicy)
	return cp
}

func cloneMap(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (t *Tap) drain() {
	defer t.drainWG.Done()
	for line := range t.lineCh {
		t.processLine(line)
	}
}

func (t *Tap) processLine(line []byte) {
	t.mu.Lock()
	t.cov.LinesSeen++
	t.mu.Unlock()

	res := t.mapper.Map(line)

	t.mu.Lock()
	switch res.Kind {
	case MatchOK:
		t.cov.LinesDecoded++
		t.cov.Matched++
		opened, closed := res.PairsOpened, res.PairsClosed
		if opened == 0 && res.PairOpened {
			opened = 1
		}
		if closed == 0 && res.PairClosed {
			closed = 1
		}
		if opened > 0 {
			t.cov.PairsOpened += opened
		}
		if closed > 0 {
			t.cov.PairsClosed += closed
		}
	case MatchUnmatched:
		t.cov.LinesDecoded++
		cappedInc(t.cov.UnmatchedByType, res.TypeKey)
	case MatchSkipped:
		t.cov.LinesDecoded++
		cappedInc(t.cov.SkippedByPolicy, res.TypeKey)
	case MatchUnparseable:
	}
	decodedKnown := res.Kind == MatchOK
	t.mu.Unlock()

	if decodedKnown {
		t.mu.Lock()
		t.lastOK = time.Now()
		t.rawAfterDecoded = false
		t.mu.Unlock()
	}

	for _, em := range res.Emissions {
		t.emit(em)
	}
}

func (t *Tap) emit(em Emission) {
	if t.emitter == nil {
		return
	}
	if size := approxSize(em.Data); size > MaxDataBytes {
		t.mu.Lock()
		t.cov.DroppedOversize++
		t.mu.Unlock()
		return
	}
	if err := t.emitter.Emit(t.engID, em.Type, em.Data, em.Metrics); err != nil {
		t.RecordScannerError(fmt.Errorf("emit %s: %w", em.Type, err))
		return
	}
	t.mu.Lock()
	t.cov.EventsEmitted++
	t.mu.Unlock()
}

func approxSize(data map[string]interface{}) int {
	n := 0
	for k, v := range data {
		n += len(k) + 8
		switch s := v.(type) {
		case string:
			n += len(s)
		case []byte:
			n += len(s)
		default:
			n += 64
		}
	}
	return n
}

func (t *Tap) stallLoop(ctx context.Context) {
	defer t.stallWG.Done()
	interval := t.stallCfg.interval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.stopCh:
			return
		case <-ticker.C:
			t.checkStall()
		}
	}
}

func (t *Tap) checkStall() {
	t.mu.Lock()
	if !t.pidSet {
		t.mu.Unlock()
		return
	}
	now := time.Now()
	elapsed := now.Sub(t.lastOK)
	if elapsed < t.stallCfg.Timeout {
		t.mu.Unlock()
		return
	}
	t.warnN++
	warnCount := t.warnN
	pid := t.pid
	timeout := t.stallCfg.Timeout
	rawSeen := t.rawSeen
	sinceRaw := now.Sub(t.lastRaw)
	rawSinceDecoded := t.rawAfterDecoded
	t.mu.Unlock()

	observation := "no_decoded_event_no_raw_output"
	message := fmt.Sprintf(
		"No decodable event and no raw output for %ds (threshold %ds). A long-running tool call and a hung process are indistinguishable from here.",
		int(elapsed.Seconds()), int(timeout.Seconds()))
	if rawSeen && rawSinceDecoded {
		observation = "no_decoded_event_raw_output_present"
		message = fmt.Sprintf(
			"No decodable event for %ds (threshold %ds), but raw output arrived %ds ago: the process is writing output this decoder does not recognise.",
			int(elapsed.Seconds()), int(timeout.Seconds()), int(sinceRaw.Seconds()))
	}

	data := map[string]interface{}{
		"observation":                      observation,
		"signal_kind":                      "observation",
		"seconds_since_decoded_event":      elapsed.Seconds(),
		"decode_silence_threshold_seconds": int(timeout.Seconds()),
		"warning_count":                    warnCount,
		"cli_pid":                          pid,
		"message":                          message,
		"note":                             "Observation, not a verdict. This says what was and was not seen on the pipe; it does not diagnose a hang and prescribes no action.",
	}
	if rawSeen {
		data["seconds_since_raw_line"] = sinceRaw.Seconds()
	}
	t.emit(Emission{Type: pevent.TelemetrySilent, Data: data})
}
