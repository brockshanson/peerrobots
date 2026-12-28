package resultjson

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestBaseDerivesElapsedFromEnvelopeStamps(t *testing.T) {
	row := &registry.Row{Verb: "ask", State: "harvested"}
	env := &envelope.Envelope{Seat: "codex", StartedAt: "2026-11-10T06:00:00Z", EndedAt: "2026-11-10T06:02:14.250Z"}
	out := Base("eng_x", row, env, 0, false)
	if out.ElapsedMS == nil || *out.ElapsedMS != 134250 {
		t.Fatalf("elapsed_ms = %v, want 134250", out.ElapsedMS)
	}
	for _, c := range []struct{ start, end string }{
		{"", "2026-11-10T06:00:00Z"},
		{"2026-11-10T06:00:00Z", "garbage"},
		{"2026-11-10T06:00:05Z", "2026-11-10T06:00:00Z"},
	} {
		env := &envelope.Envelope{Seat: "codex", StartedAt: c.start, EndedAt: c.end}
		if got := Base("eng_x", row, env, 0, false).ElapsedMS; got != nil {
			t.Errorf("start=%q end=%q: elapsed_ms = %d, want null", c.start, c.end, *got)
		}
	}
}
