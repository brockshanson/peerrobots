package selfcheck

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestARehearsalRunsTheChecksFreshAndNeverTheJob(t *testing.T) {
	passes := func(ctx context.Context) Report {
		if err := Rehearsed(ctx); err != nil {
			t.Errorf("a check could not start its own program: %v", err)
		}
		return Report{Attempts: []Attempt{Trial{Limit: Files, Owner: Peer, What: "x", Reached: true, Free: true, Allowed: true}.Attempt()}}
	}
	if err := Rehearsed(context.Background()); err != nil {
		t.Errorf("an ordinary job was stopped: %v", err)
	}
	s := &Store{Dir: filepath.Join(t.TempDir(), "checks")}
	key := testKey()
	runs := 0
	counted := func(ctx context.Context) Report { runs++; return passes(ctx) }
	for range 2 {
		if err := s.Once(context.Background(), key, counted, Files); err != nil {
			t.Fatal(err)
		}
	}
	ctx, r := Rehearse(context.Background())
	if err := s.Once(ctx, key, counted, Files); err != nil || runs != 2 {
		t.Errorf("%d runs, %v: a rehearsal must check again", runs, err)
	}
	if _, reached, _ := r.Result(); reached {
		t.Error("the job was reached too early")
	}
	if err := Rehearsed(ctx); !errors.Is(err, ErrRehearsed) {
		t.Errorf("the job could start: %v", err)
	}
	if held, reached, problem := r.Result(); !slices.Equal(held, []Limit{Files}) || !reached || problem != nil {
		t.Errorf("held %v, reached %t, %v", held, reached, problem)
	}
	ctx, r = Rehearse(context.Background())
	_ = Check(ctx, func(context.Context) Report { return Report{Stopped: errors.New("no")} }, Files)
	if held, _, problem := r.Result(); len(held) != 0 || problem == nil {
		t.Errorf("a check that could not finish counts: %v %v", held, problem)
	}
}
