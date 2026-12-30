package selfcheck

import (
	"context"
	"errors"
	"slices"
	"sync"
)

var ErrRehearsed = errors.New("peer ran only the checks, not the job")

type rehearsalKey struct{}

type Rehearsal struct {
	mu     sync.Mutex
	held   []Limit
	failed *Problem
	note   string
	ended  bool
}

func Rehearse(ctx context.Context) (context.Context, *Rehearsal) {
	r := &Rehearsal{}
	return context.WithValue(ctx, rehearsalKey{}, r), r
}

func rehearsing(ctx context.Context) *Rehearsal {
	r, _ := ctx.Value(rehearsalKey{}).(*Rehearsal)
	return r
}

func Rehearsed(ctx context.Context) error {
	r := rehearsing(ctx)
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = true
	return ErrRehearsed
}

func (r *Rehearsal) add(found Finding, want []Limit) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := explain(found).(*Problem); ok {
		r.failed = p
		return
	}
	if found.Note != "" {
		r.note = found.Note
	}
	for _, limit := range want {
		if !slices.Contains(r.held, limit) {
			r.held = append(r.held, limit)
		}
	}
}

func (r *Rehearsal) Note() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.note
}

func (r *Rehearsal) Result() (held []Limit, reachedJob bool, problem *Problem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.held), r.ended, r.failed
}
