package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentTUILog(t *testing.T) {
	const workers, rounds = 3, 16
	proctest.Run(t, workers, nil, func(p *proctest.Process) {
		path := filepath.Join(p.Dir, "debug.log")
		t.Setenv(LogSinkEnv, path)
		closeLog := redirectLog()
		defer closeLog()
		log.SetFlags(0)
		for i := range rounds {
			line := fmt.Sprintf("worker-%d-%d", p.Index, i)
			log.Print(line)
			if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), line+"\n") {
				t.Fatalf("missing %q: %v", line, err)
			}
		}
	}, func(dir string) {
		b, err := os.ReadFile(filepath.Join(dir, "debug.log"))
		if err != nil || strings.Count(string(b), "\n") != workers*rounds {
			t.Fatalf("log: %q %v", b, err)
		}
		for w := range workers {
			for i := range rounds {
				want := fmt.Sprintf("worker-%d-%d\n", w, i)
				if strings.Count(string(b), want) != 1 {
					t.Errorf("expected %q once", want)
				}
			}
		}
	})
}
