package sitepipe

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentPanelChecks(t *testing.T) {
	dir := t.TempDir()
	const voices = 4
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ready := make(chan struct{}, voices)
	release := make(chan struct{})
	done := make(chan error, voices)
	for range voices {
		go func() {
			done <- Check(ctx, io.Discard, dir, "stand-in", func(ctx context.Context, _ *Model, log func(siteproxy.Event)) error {
				ready <- struct{}{}
				select {
				case <-release:
					log(siteproxy.Event{Host: CheckSite})
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
	}
	for range voices {
		select {
		case <-ready:
		case err := <-done:
			t.Fatalf("voice exited before all checks ran: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	for range voices {
		if err := <-done; err != nil {
			t.Errorf("a successful check failed to save: %v", err)
		}
	}
	key, err := checkKey("stand-in")
	if err != nil {
		t.Fatal(err)
	}
	if keys := checked(filepath.Join(dir, "checked.json")); len(keys) != 1 || keys[0] != key {
		t.Fatalf("saved %q, want %q", keys, key)
	}
}

func TestFailedCheckPublicationCleansUp(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "checked.json")
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := remember(file, "not saved"); err == nil {
		t.Fatal("replaced a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "checked.json" && entry.Name() != "checked.json.lock" {
			t.Errorf("left %s behind", entry.Name())
		}
	}
}

func TestConcurrentRememberKeepsDistinctChecks(t *testing.T) {
	file := func(dir string) string { return filepath.Join(dir, "checked.json") }
	proctest.Run(t, 4, nil, func(p *proctest.Process) {
		for i := range 5 {
			key := fmt.Sprint(5*p.Index + i)
			p.Barrier()
			if err := remember(file(p.Dir), key); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(checked(file(p.Dir)), key) {
				t.Fatalf("lost %q immediately after save", key)
			}
		}
	}, func(dir string) {
		keys := checked(file(dir))
		for i := range 20 {
			if !slices.Contains(keys, fmt.Sprint(i)) {
				t.Fatalf("lost check %d, got %v", i, keys)
			}
		}
		if err := remember(file(dir), keys[0]); err != nil {
			t.Fatal(err)
		}
		if got := checked(file(dir)); !slices.Equal(got, keys) {
			t.Fatalf("duplicate displaced a check: %v -> %v", keys, got)
		}
		if err := remember(file(dir), "new"); err != nil {
			t.Fatal(err)
		}
		if got := checked(file(dir)); !slices.Equal(got, append(keys[1:], "new")) {
			t.Fatalf("wrong 20 most recent checks: %v", got)
		}
	})
}
