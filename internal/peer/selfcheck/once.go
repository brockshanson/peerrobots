package selfcheck

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
)

const checkVersion = "1"

var thisPeer = sync.OnceValues(func() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	sum, err := agyfreeze.SHA256File(path)
	if err != nil {
		return "", err
	}
	return hashOf([]string{sum, buildinfo.Version, buildinfo.Commit}), nil
})

func NewKey(seat, path, install string, job Job, launch Launch, policies ...string) Key {
	k := Key{Seat: seat, Path: path, Install: install, Launch: launch.Hash(), Job: job, Worktree: job != Ask, Check: checkVersion}
	var err error
	if k.Peer, err = thisPeer(); err != nil {
		return Key{}
	}
	if k.System, err = ThisSystem(nil, policies...); err != nil {
		return Key{}
	}
	return k
}

func (s *Store) Once(ctx context.Context, key Key, run func(context.Context) Report, want ...Limit) error {
	check := func(ctx context.Context) Finding {
		if s.Tell != nil && rehearsing(ctx) == nil {
			fmt.Fprintf(s.Tell, "peer: checking once that %s's sandbox blocks what it should; this takes a few seconds\n", cmp.Or(key.Seat, "this agent"))
		}
		return settle(ctx, run, want...)
	}
	r, err := s.Check(ctx, key, rehearsing(ctx) != nil, check)
	if err == nil && r.Reused && r.Verdict != Pass {
		r, err = s.Check(ctx, key, true, check)
	}
	if err != nil && r.Verdict != Fail {
		r = Result{Finding: Finding{Problem: err.Error()}}
	}
	if r.Finding.Note != "" && s.Note != nil {
		s.Note(r.Finding.Note)
	}
	err = explain(r.Finding)
	if p, ok := err.(*Problem); ok {
		p.Seat = key.Seat
	}
	return err
}
