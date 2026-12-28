package resultread

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/refusal"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestWarningsNameWhoRefused(t *testing.T) {
	for _, tc := range []struct {
		status     envelope.Status
		code, want string
	}{
		{envelope.StatusRefused, "seat_unavailable", "peer refused seat_unavailable: why"},
		{envelope.StatusRefused, refusal.CodeProviderRefused, "provider_authored error provider_refused: why"},
		{envelope.StatusError, "provider_invocation_failed", "provider_authored error provider_invocation_failed: why"},
	} {
		got := Warnings(&envelope.Envelope{Status: tc.status, Error: &envelope.Error{Code: tc.code, Message: "why"}})
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s/%s = %q, want %q", tc.status, tc.code, got, tc.want)
		}
	}
}
