//go:build failpoint

package failpoint

import (
	"fmt"
	"strings"
	"testing"
)

func TestOccurrenceSelectorFiresOnlyOnSelectedHit(t *testing.T) {
	name := fmt.Sprintf("statecheck.test.%s", strings.ReplaceAll(t.Name(), "/", "."))
	t.Setenv("PEER_FAILPOINT", name+"@2:panic")
	Hit(name)

	deferred := false
	func() {
		defer func() {
			deferred = recover() != nil
		}()
		Hit(name)
	}()
	if !deferred {
		t.Fatal("second hit did not fire selected failpoint occurrence")
	}
}

func TestParseSelector(t *testing.T) {
	for _, tc := range []struct {
		input    string
		wantName string
		wantHit  int
		wantErr  bool
	}{
		{input: "registry.update.after-lock", wantName: "registry.update.after-lock", wantHit: 1},
		{input: "events.append.after-write@4", wantName: "events.append.after-write", wantHit: 4},
		{input: "events.append@0", wantErr: true},
		{input: "events.append@x", wantErr: true},
	} {
		name, hit, err := parseSelector(tc.input)
		if (err != nil) != tc.wantErr || name != tc.wantName || hit != tc.wantHit {
			t.Errorf("parseSelector(%q) = (%q, %d, %v), want (%q, %d, err=%t)", tc.input, name, hit, err, tc.wantName, tc.wantHit, tc.wantErr)
		}
	}
}
