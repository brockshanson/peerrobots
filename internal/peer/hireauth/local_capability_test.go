package hireauth

import (
	"context"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"testing"
)

func TestLocalCapabilitySharesRuntimeGate(t *testing.T) {
	for _, mode := range []string{"positive", "dirty", "missing", "canceled", "invalid_root"} {
		t.Run(mode, func(t *testing.T) {
			c, x, clean := runtimeFixture(t)
			look, release, runners := 0, 0, 0
			oldLook := c.Dependencies.LookPath
			c.Dependencies.LookPath = func(n string) (string, error) {
				look++
				if mode == "missing" {
					return "", errors.New("owned missing")
				}
				return oldLook(n)
			}
			c.Dependencies.CleanRelease = func() bool { release++; return *clean }
			c.Dependencies.Runner = func(string, string) (bead.Runner, error) { runners++; return bead.NoopRunner{}, nil }
			if mode == "dirty" {
				*clean = false
			}
			if mode == "invalid_root" {
				c.LogDir = "relative"
			}
			ctx := context.Background()
			if mode == "canceled" {
				v, cancel := context.WithCancel(ctx)
				cancel()
				ctx = v
			}
			err := CheckLocalCapability(ctx, c)
			if runners != 0 {
				t.Fatal("local capability constructed runner")
			}
			if (err == nil) != (mode == "positive") {
				t.Fatal("local result", err)
			}
			_, prepareErr := Prepare(ctx, c, x)
			if (prepareErr == nil) != (mode == "positive") {
				t.Fatal("runtime local gate disagreement", prepareErr)
			}
			if mode == "positive" && (runners != 1 || look != 2 || release != 2) {
				t.Fatal("shared gate not exercised", runners, look, release)
			}
			if mode != "positive" && runners != 0 {
				t.Fatal("invalid capability constructed runner")
			}
			t.Logf("local lookups=%d release_reads=%d runner_constructions=%d", look, release, runners)
		})
	}
}
