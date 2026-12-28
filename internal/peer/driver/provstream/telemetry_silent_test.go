package provstream

import (
	"regexp"
	"strings"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

var executableish = regexp.MustCompile(`(?i)\b(kill|pkill|killall|sudo|rm)\s+-|\bkill\s+\d+`)

func newStallTap(t *testing.T, timeout time.Duration) (*Tap, *recordingEmitter) {
	t.Helper()
	rec := &recordingEmitter{ch: make(chan Emission, 8)}
	tap := &Tap{
		mapper:   lineMapper{},
		emitter:  rec,
		lineCh:   make(chan []byte, 8),
		stopCh:   make(chan struct{}),
		cov:      Coverage{UnmatchedByType: map[string]int{}, SkippedByPolicy: map[string]int{}},
		stallCfg: StallConfig{Timeout: timeout, CheckInterval: timeout / 2},
	}
	return tap, rec
}

func TestOa5_SilenceSignalCarriesNoRemedy(t *testing.T) {
	tap, rec := newStallTap(t, 10*time.Millisecond)
	tap.Started(99999)
	time.Sleep(15 * time.Millisecond)
	tap.checkStall()

	em := receive(t, rec)
	if em.Type != pevent.TelemetrySilent {
		t.Fatalf("emitted type = %q, want %q", em.Type, pevent.TelemetrySilent)
	}
	if _, present := em.Data["kill_command"]; present {
		t.Fatalf("payload still carries kill_command: %v", em.Data["kill_command"])
	}
	for k, v := range em.Data {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if executableish.MatchString(s) {
			t.Fatalf("payload field %q reads as an executable command: %q", k, s)
		}
	}
	if em.Data["signal_kind"] != "observation" {
		t.Fatalf("signal_kind = %v, want \"observation\"", em.Data["signal_kind"])
	}
	if _, ok := em.Data["seconds_since_decoded_event"].(float64); !ok {
		t.Fatalf("seconds_since_decoded_event missing or not a number: %v", em.Data["seconds_since_decoded_event"])
	}
	if pid, _ := em.Data["cli_pid"].(int); pid != 99999 {
		t.Fatalf("cli_pid = %v, want 99999 (the pid Started recorded)", em.Data["cli_pid"])
	}
}

func TestOa5_UndecodableOutputIsNotSilence(t *testing.T) {
	tap, rec := newStallTap(t, 20*time.Millisecond)
	tap.Started(4242)

	tap.Line([]byte("bad"))
	time.Sleep(25 * time.Millisecond)
	tap.checkStall()

	em := receive(t, rec)
	if got := em.Data["observation"]; got != "no_decoded_event_raw_output_present" {
		t.Fatalf("observation = %v, want no_decoded_event_raw_output_present", got)
	}
	since, ok := em.Data["seconds_since_raw_line"].(float64)
	if !ok {
		t.Fatalf("seconds_since_raw_line missing: %v", em.Data)
	}
	decoded, _ := em.Data["seconds_since_decoded_event"].(float64)
	if since > decoded {
		t.Fatalf("seconds_since_raw_line (%v) should not exceed seconds_since_decoded_event (%v) — the raw line came after the last decoded event", since, decoded)
	}
	if msg, _ := em.Data["message"].(string); strings.Contains(msg, "No output") {
		t.Fatalf("message still claims there was no output when raw output arrived: %q", msg)
	}
}

func TestOa5_GenuineSilenceOmitsTheRawClock(t *testing.T) {
	tap, rec := newStallTap(t, 10*time.Millisecond)
	tap.Started(7)
	time.Sleep(15 * time.Millisecond)
	tap.checkStall()

	em := receive(t, rec)
	if got := em.Data["observation"]; got != "no_decoded_event_no_raw_output" {
		t.Fatalf("observation = %v, want no_decoded_event_no_raw_output", got)
	}
	if _, present := em.Data["seconds_since_raw_line"]; present {
		t.Fatalf("seconds_since_raw_line should be absent when nothing was ever observed, got %v", em.Data["seconds_since_raw_line"])
	}
}

func receive(t *testing.T, rec *recordingEmitter) Emission {
	t.Helper()
	select {
	case em := <-rec.ch:
		return em
	default:
		t.Fatal("checkStall emitted nothing")
		return Emission{}
	}
}

func TestOzo_TheTwoClocksAreReadAtOneInstant(t *testing.T) {
	const rounds = 64
	for i := 0; i < rounds; i++ {
		tap, rec := newStallTap(t, time.Millisecond)
		tap.Started(4242)
		tap.Line([]byte("bad"))
		time.Sleep(2 * time.Millisecond)
		tap.checkStall()

		em := receive(t, rec)
		raw, ok := em.Data["seconds_since_raw_line"].(float64)
		if !ok {
			t.Fatalf("round %d: seconds_since_raw_line missing: %v", i, em.Data)
		}
		decoded, ok := em.Data["seconds_since_decoded_event"].(float64)
		if !ok {
			t.Fatalf("round %d: seconds_since_decoded_event missing: %v", i, em.Data)
		}
		// Not older is the invariant, not strictly younger: on windows the
		// monotonic clock can give Started and Line the same tick, and then
		// both clocks are honestly equal. A two-read implementation would
		// still show the defect this pins, as raw > decoded.
		if raw > decoded {
			t.Fatalf("round %d: seconds_since_raw_line (%v) > seconds_since_decoded_event (%v) — "+
				"the raw line arrived AFTER the last decoded event, so its clock must not read older; "+
				"two time.Since calls for one event cannot express that", i, raw, decoded)
		}
		if got := em.Data["observation"]; got != "no_decoded_event_raw_output_present" {
			t.Fatalf("round %d: observation = %v, want no_decoded_event_raw_output_present", i, got)
		}
	}
}
