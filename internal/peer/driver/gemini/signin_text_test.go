package gemini

import (
	"strings"
	"testing"
)

func TestUnmeasuredSignInSaysWhatToDo(t *testing.T) {
	msg := unmeasuredSignInError("darwin", "1.6.2").Error()
	for _, want := range []string{"1.6.2", "darwin", "PEER_AGY_BIN", agyVersionMeasured, "update peer"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal does not name %q, so a reader learns only what peer declined to do: %s", want, msg)
		}
	}
}

func TestUnmeasuredSignInWithoutAVersionStillSaysWhatToDo(t *testing.T) {
	msg := unmeasuredSignInError("darwin", "").Error()
	if !strings.Contains(msg, "PEER_AGY_BIN") || !strings.Contains(msg, agyVersionMeasured) {
		t.Errorf("the no-version refusal leaves the reader with nothing to try: %s", msg)
	}
}

func TestUnmeasuredSignInNamesThisPlatformsOwnPin(t *testing.T) {
	withDistinctAgyPins(t)
	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, version := range []string{"9.9.9", ""} {
			if msg := unmeasuredSignInError(platform, version).Error(); !strings.Contains(msg, "PEER_AGY_BIN to agy "+agyPinFor(platform)) {
				t.Errorf("%s: the refusal does not name the version measured there, %s: %s", platform, agyPinFor(platform), msg)
			}
		}
	}
}
