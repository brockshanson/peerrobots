package lockfile

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentLockCreation(t *testing.T) {
	const writers = 4
	proctest.Run(t, writers, nil, func(p *proctest.Process) {
		for i := range 24 {
			path := filepath.Join(p.Dir, fmt.Sprintf("record-%d", i))
			p.Barrier()
			unlock, err := Acquire(path+".lock", 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(before, byte(p.Index)), 0o600); err != nil {
				t.Fatal(err)
			}
			unlock()
			p.Barrier()
			got, err := os.ReadFile(path)
			if err != nil || len(got) != writers {
				t.Fatalf("round %d, got %v: %v", i, got, err)
			}
			mask := 0
			for _, index := range got {
				mask |= 1 << index
			}
			if mask != 1<<writers-1 {
				t.Fatalf("round %d, duplicate writer in %v", i, got)
			}
		}
	}, nil)
}
