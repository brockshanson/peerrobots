package authloc

import (
	"reflect"
	"testing"
)

func TestCarriedForwardNamesExactlyTheNewestMeasuredLocations(t *testing.T) {
	measured, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.6.0")
	if !ok || measured.Evidence != SourceConfirmed {
		t.Fatalf("1.6.0 is the newest measured darwin row; got %+v ok=%v", measured, ok)
	}
	carried, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.6.9")
	if !ok {
		t.Fatal("a version past every measured row must carry the newest measured locations forward")
	}
	if carried.Evidence != CarriedForward {
		t.Fatalf("evidence = %q, want %q: a carried row must never read as measured", carried.Evidence, CarriedForward)
	}
	if !reflect.DeepEqual(carried.Locations, measured.Locations) {
		t.Fatalf("carried locations = %+v, want exactly the measured ones %+v: a carried row may not name a location nobody measured", carried.Locations, measured.Locations)
	}
}

func TestVersionInsideAHoleBetweenMeasuredRowsIsNotCarried(t *testing.T) {
	if _, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.5.33"); ok {
		t.Fatal("1.5.33 sits below a later measured row, which is evidence the layout moved at that boundary; it must stay an absence")
	}
}

func TestAnUnmeasuredPlatformIsStillRefusedWithoutReachingTheCarry(t *testing.T) {
	row, ok := FindForVersion(SeatClaude, PlatformWindows, "9.9.9")
	if !ok || row.Evidence != Unmeasured {
		t.Fatalf("windows row = %+v ok=%v, want the unmeasured row", row, ok)
	}
}

func TestAVersionThatDoesNotParseIsRefused(t *testing.T) {
	for _, v := range []string{"", "nightly", "not a version", "1.6.x"} {
		if row, ok := FindForVersion(SeatGemini, PlatformDarwin, v); ok {
			t.Errorf("agy %q selected %+v: a version peer cannot compare must never choose a credential layout by guess", v, row)
		}
	}
}

func TestAPrereleasePastTheNewestRowIsStillCarried(t *testing.T) {
	row, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.7.0-rc.1+build")
	if !ok || row.Evidence != CarriedForward {
		t.Fatalf("agy 1.7.0-rc.1 = %+v ok=%v: a prerelease above every measured row is a version peer can compare, not a guess", row, ok)
	}
}

func TestAPrereleaseBelowTheNewestRowIsRefused(t *testing.T) {
	if row, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.6.2-rc.1+build"); ok {
		t.Fatalf("agy 1.6.2-rc.1 selected %+v: it sorts below the measured 1.6.2 row, so a row above it says the layout moved there", row)
	}
}
