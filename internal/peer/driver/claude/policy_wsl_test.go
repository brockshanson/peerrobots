//go:build !windows

package claude

import (
	"context"
	"errors"
	"testing"
)

func TestAWindowsRegistryThatDoesNotAnswerStopsTheJob(t *testing.T) {
	for name, tc := range map[string]struct {
		out   string
		err   error
		found int
		stops bool
	}{
		"no policy": {err: errors.New("exit status 1")},
		"timed out": {out: "REG_SZ {}", err: context.DeadlineExceeded, found: len(registryKeys), stops: true},
		"answered":  {out: "Settings REG_SZ {}", found: len(registryKeys)},
	} {
		values := askRegistry(func(string) ([]byte, error) { return []byte(tc.out), tc.err })
		p := readPolicy(nil, values...)
		if len(values) != tc.found || (p.stops(true) != nil) != tc.stops {
			t.Errorf("%s: %d values, %v", name, len(values), p.stops(true))
		}
	}
}
