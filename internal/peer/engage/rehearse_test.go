package engage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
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

type placeLauncher struct {
	checkingLauncher
	work string
}

func (*placeLauncher) Seat() driver.SeatID { return "gemini" }

func (l *placeLauncher) Invoke(ctx context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	l.work = *e.Workdir
	return l.checkingLauncher.Invoke(ctx, e, "")
}

func TestDoctorTriesGeminiWhereItsJobsRun(t *testing.T) {
	home, err := os.MkdirTemp(".", "home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	if home, err = filepath.Abs(home); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	getenv := func(name string) string { return map[string]string{"HOME": home}[name] }
	want := gemini.OutsideTemp(filepath.Join(stateroot.FromEnv(getenv), "fence-rehearsal"), getenv)
	for _, verb := range []string{"ask", "hire"} {
		l := &placeLauncher{}
		if _, _, err := RehearseChecks(context.Background(), getenv, verb, l, ""); err != nil {
			t.Fatal(err)
		}
		real, err := filepath.EvalSymlinks(want)
		if err != nil || filepath.Dir(filepath.Dir(l.work)) != real {
			t.Errorf("%s: tried in %s, want a folder in %s (%v)", verb, l.work, real, err)
		}
	}
}

type openingChecker struct {
	checkingLauncher
	view *project.View
}

func (*openingChecker) OpenProject() bool { return true }

func (l *openingChecker) Invoke(ctx context.Context, e *driver.Engagement, _ string) (*envelope.Envelope, error) {
	l.view = e.Project
	return l.checkingLauncher.Invoke(ctx, e, "")
}

func TestDoctorTriesAnAskThatMayReadAnythingWithItsProject(t *testing.T) {
	for policy, want := range map[string]bool{"anything": true, "worktree": false} {
		l := &openingChecker{}
		if _, _, err := RehearseChecks(t.Context(), policyEnv(t, map[string]string{"read": policy}), "ask", l, ""); err != nil && want {
			t.Fatal(err)
		}
		if (l.view != nil) != want {
			t.Errorf("%s: %+v", policy, l.view)
		}
	}
}
