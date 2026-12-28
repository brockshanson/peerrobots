package envallow

import (
	"runtime"
	"testing"
)

func TestNewSet_SeatNamesAndPlatformNames(t *testing.T) {
	set := NewSet("PATH", "HOME")
	if !Has(set, "PATH") || !Has(set, "HOME") {
		t.Fatal("seat names must be in the set")
	}
	if Has(set, "PEER_CANARY_SECRET") {
		t.Fatal("a name nobody listed must not be in the set")
	}
	if runtime.GOOS == "windows" {
		if !Has(set, "Path") || !Has(set, "SystemRoot") || !Has(set, "SYSTEMROOT") {
			t.Fatal("windows: Path and SystemRoot must match case-insensitively")
		}
	} else {
		if Has(set, "Path") || Has(set, "SystemRoot") {
			t.Fatal("unix: matching stays exact and the list stays the seat's own")
		}
	}
}
