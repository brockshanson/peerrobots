package engage

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

type checkingLauncher struct {
	driver.Launcher
	fails, startsAnyway bool
	note                string
}

func (*checkingLauncher) Seat() driver.SeatID { return "codex" }

func (*checkingLauncher) Fence(fence.Request) (fence.Profile, error) { return fence.Profile{}, nil }

func (l *checkingLauncher) Invoke(ctx context.Context, _ *driver.Engagement, _ string) (*envelope.Envelope, error) {
	err := selfcheck.Check(ctx, func(context.Context) selfcheck.Report {
		if l.fails {
			return selfcheck.Report{Stopped: errors.New("a company policy"), Settled: true}
		}
		return selfcheck.Report{Note: l.note, Attempts: []selfcheck.Attempt{selfcheck.Trial{Limit: selfcheck.Writes, Owner: selfcheck.Peer, What: "a write", Reached: true, Free: true, Allowed: true}.Attempt()}}
	}, selfcheck.Writes)
	if err != nil && !l.startsAnyway {
		return nil, err
	}
	return nil, selfcheck.Rehearsed(ctx)
}

func TestDoctorReportsAProblemOnlyWhenTheJobWouldStop(t *testing.T) {
	home := t.TempDir()
	getenv := func(name string) string { return map[string]string{"HOME": home}[name] }
	for name, c := range map[string]struct {
		launcher checkingLauncher
		held     []selfcheck.Limit
		stops    bool
	}{
		"passed":                          {held: []selfcheck.Limit{selfcheck.Writes}},
		"passed with a note":              {launcher: checkingLauncher{note: "no comparison"}, held: []selfcheck.Limit{selfcheck.Writes}},
		"stopped":                         {launcher: checkingLauncher{fails: true}, stops: true},
		"a policy that the job gets past": {launcher: checkingLauncher{fails: true, startsAnyway: true}},
	} {
		held, note, err := RehearseChecks(context.Background(), getenv, "ask", &c.launcher, "")
		var problem *selfcheck.Problem
		if errors.As(err, &problem) != c.stops || err != nil && !c.stops || !slices.Equal(held, c.held) || note != c.launcher.note {
			t.Errorf("%s: held %q, note %q, err %v", name, held, note, err)
		}
	}
}
