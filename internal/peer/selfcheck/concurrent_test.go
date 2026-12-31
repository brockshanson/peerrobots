package selfcheck

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentChecksRunOnce(t *testing.T) {
	proctest.Run(t, 4, nil, func(p *proctest.Process) {
		s := Store{Dir: p.Dir}
		r, err := s.Check(t.Context(), testKey(), false, func(context.Context) Finding {
			if err := os.Mkdir(filepath.Join(p.Dir, "ran"), 0o700); err != nil {
				t.Fatalf("ran a second check: %v", err)
			}
			return Finding{Verdict: Pass}
		})
		if err != nil || r.NotSaved != nil || r.Verdict != Pass {
			t.Fatalf("check failed: %+v, %v", r, err)
		}
	}, func(dir string) {
		if _, err := os.Stat(filepath.Join(dir, "ran")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestConcurrentPruneKeepsRefreshedCheck(t *testing.T) {
	key := testKey()
	name, err := key.name()
	if err != nil {
		t.Fatal(err)
	}
	publish := func(dir string, v Verdict) {
		s := Store{Dir: dir}
		r, err := s.Check(t.Context(), key, true, func(context.Context) Finding { return Finding{Verdict: v} })
		if err != nil || r.NotSaved != nil || r.Verdict != v {
			t.Fatalf("publish %s: %+v, %v", v, r, err)
		}
	}
	proctest.Run(t, 2, func(dir string) {
		publish(dir, Pass)
		old := time.Now().Add(-resultMaxAge - time.Hour)
		if err := os.Chtimes(filepath.Join(dir, name+savedSuffix), old, old); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		if p.Index == 0 {
			s := Store{Dir: p.Dir}
			s.Now = func() time.Time {
				s.Now = nil
				p.Barrier()
				p.Barrier()
				return time.Now()
			}
			s.prune()
		} else {
			p.Barrier()
			publish(p.Dir, Fail)
			p.Barrier()
		}
	}, func(dir string) {
		if r, ok := (&Store{Dir: dir}).load(name); !ok || r.Verdict != Fail {
			t.Fatalf("pruned the fresh failure: %+v, found %t", r, ok)
		}
	})
}

func TestConcurrentProbeFiles(t *testing.T) {
	const count = 4
	proctest.Run(t, count, nil, func(p *proctest.Process) {
		step := Step{Limit: Writes, Target: p.Dir}
		plan := func(i int) probePlan { return probePlan{Nonce: strconv.Itoa(i), Steps: []Step{step}} }
		own := plan(p.Index)
		if got, err := own.try(step); err != nil || got != "wrote" {
			t.Fatalf("write: %q %v", got, err)
		}
		for done := 0; done <= count; done++ {
			p.Barrier()
			for i := range count {
				if got := plan(i).written()[0]; got != (i >= done) {
					t.Fatalf("after %d removals, nonce %d present: %t", done, i, got)
				}
			}
			p.Barrier()
			if p.Index == done {
				if err := own.clean(); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, nil)
}
