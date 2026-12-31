package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentPendingAndHarvest(t *testing.T) {
	const workers, rounds = 3, 6
	proctest.Run(t, workers, nil, func(p *proctest.Process) {
		queue, claims := filepath.Join(p.Dir, "pending"), filepath.Join(p.Dir, "harvested")
		for i := range rounds {
			id := fmt.Sprintf("eng_%d_%d", p.Index, i)
			if err := enqueuePending(queue, "session", PendingEntry{EngagementID: id, SubagentType: "worker", HarvestPath: id}); err != nil {
				t.Fatal(err)
			}
			if entries, err := peekPending(queue, "session"); err != nil || len(entries) == 0 {
				t.Fatalf("pending: %+v, %v", entries, err)
			}
			p.Barrier()
			got, err := popOldestPending(queue, "session", "worker")
			if err != nil || got == nil || got.HarvestPath != got.EngagementID {
				t.Fatalf("pop: %+v, %v", got, err)
			}
			if err := os.Mkdir(filepath.Join(p.Dir, got.EngagementID), 0o700); err != nil {
				t.Fatal(err)
			}
			for n := range workers {
				key := fmt.Sprintf("eng_%d_%d", n, i)
				if won, err := claimHarvest(claims, "session", key); err != nil {
					t.Fatal(err)
				} else if won {
					if err := os.Mkdir(filepath.Join(p.Dir, key+".winner"), 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}
			p.Barrier()
		}
	}, func(dir string) {
		if pending, err := peekPending(filepath.Join(dir, "pending"), "session"); err != nil || len(pending) != 0 {
			t.Fatalf("left %+v, %v", pending, err)
		}
		for n := range workers {
			for i := range rounds {
				key := fmt.Sprintf("eng_%d_%d", n, i)
				for _, suffix := range []string{"", ".winner"} {
					if _, err := os.Stat(filepath.Join(dir, key+suffix)); err != nil {
						t.Fatal(err)
					}
				}
				if won, err := claimHarvest(filepath.Join(dir, "harvested"), "session", key); err != nil || won {
					t.Fatalf("lost harvest claim for %s: %v", key, err)
				}
			}
		}
	})
}
