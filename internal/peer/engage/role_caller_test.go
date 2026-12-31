package engage

import (
	"context"
	"io"
	"maps"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

const testCallerID = "eng_01arz3ndektsv4rrffq69g5fav"

func callerEnv(t *testing.T, id string, change map[string]string) func(string) string {
	t.Helper()
	limits := role.Limits{"read": "anything", "write": "anything", "web": "on", "net": "anything", "services": "anything", "ledger": "write", "secrets": "anything"}
	maps.Copy(limits, change)
	home := t.TempDir()
	return func(name string) string {
		switch name {
		case role.EnvCallerID:
			return id
		case role.EnvCallerLimits:
			return limits.Summary()
		case "XDG_CONFIG_HOME", "APPDATA", "HOME", "USERPROFILE":
			return home
		}
		return ""
	}
}

type callerLauncher struct {
	*roleLauncher
	saw role.Caller
}

func (l *callerLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.saw = e.Caller
	return l.roleLauncher.Invoke(ctx, e, brief)
}

func TestARoleOneNotchAboveItsCallerIsRefused(t *testing.T) {
	for _, name := range role.LimitNames() {
		words := role.LimitWords(name)
		opts := testOpts(t, "hello")
		opts.BudgetGetenv = callerEnv(t, testCallerID, map[string]string{name: words[0]})
		opts.Role = testRole(t, map[string]string{name: words[1]}, "")
		l := newRoleLauncher(t)
		_, err := Ask(context.Background(), opts, l)
		wantRefusal(t, err, role.CodeOverCaller, name)
		if l.starts != 0 {
			t.Fatalf("%s: the refused launch started a peer", name)
		}
		wantAbsent(t, opts.RegistryRoot, opts.BlobRoot, opts.EnvelopeRoot)
	}
}

func TestACallersLimitsCoverALaunchWithNoRole(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.BeadRunner = &mintLedgerProbe{}
	opts.Getenv = callerEnv(t, testCallerID, map[string]string{"write": "scratch"})
	l := newRoleLauncher(t)
	_, err := Hire(context.Background(), opts, l)
	wantRefusal(t, err, role.CodeCallerNotHeld, "write")
	if l.starts != 0 {
		t.Fatal("the refused hire started a peer")
	}
	wantAbsent(t, opts.RegistryRoot, opts.WorktreeRoot)
}

func TestARoleAnAgentWroteNeverOpensMoreThanAPlainLaunch(t *testing.T) {
	plain := role.UnstatedLimits()
	for _, name := range role.LimitNames() {
		words := role.LimitWords(name)
		if plain[name] == words[len(words)-1] {
			continue
		}
		limits := maps.Clone(plain)
		limits[name] = words[len(words)-1]
		opts := testOpts(t, "hello")
		opts.Role = testRole(t, limits, "")
		opts.Role.ByCaller = true
		_, err := Ask(context.Background(), opts, newRoleLauncher(t))
		wantRefusal(t, err, role.CodeOverCaller, name)
	}
}

func TestALaunchWithinItsCallerRunsAndPassesOnWhatItWasHeldTo(t *testing.T) {
	opts := testOpts(t, "hello")
	opts.BudgetGetenv = callerEnv(t, testCallerID, nil)
	opts.Role = testRole(t, nil, "")
	opts.Role.ByCaller = true
	l := &callerLauncher{roleLauncher: newRoleLauncher(t)}
	res, err := Ask(context.Background(), opts, l)
	if err != nil {
		t.Fatal(err)
	}
	row, err := registry.Load(opts.RegistryRoot, res.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	if row.CallerEngagementID != testCallerID || row.Role == nil || row.Role.DefinedBy != "caller" {
		t.Fatalf("row records caller %q, role %+v", row.CallerEngagementID, row.Role)
	}
	if l.saw.ID != res.EngagementID || !maps.Equal(l.saw.Limits, role.Limits(row.Grant)) {
		t.Fatalf("the peer was told %+v; the row grants %v", l.saw, row.Grant)
	}
	if err := l.saw.Limits.Validate(); err != nil {
		t.Fatalf("the peer was told limits its own launches cannot read: %v", err)
	}
	if got := l.saw.Limits.Within(role.UnstatedLimits()); got != "" {
		t.Fatalf("a plain ask passed on more than a plain launch gets: %s in %v", got, l.saw.Limits)
	}
}

func TestAnUnenforcedWebLimitIsNotPassedOnAsPermission(t *testing.T) {
	l := newRoleLauncher(t)
	l.honour = map[fence.Slat]bool{mediatedOnly: true}
	for _, verb := range []string{"ask", "hire"} {
		if got := LaunchReach(verb, l, nil, nil, nil); got.Bounds["web"].Held || got.Grant()["web"] != "off" {
			t.Errorf("%s: web bound %+v, granted %q", verb, got.Bounds["web"], got.Grant()["web"])
		}
	}
	l = newRoleLauncher(t)
	if got := LaunchReach("ask", l, testRole(t, webLimits, ""), nil, nil).Grant()["web"]; got != "on" {
		t.Errorf("a role with web search passes on web: %s", got)
	}
}

func (l *readLimitLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	l.caller = e.Caller
	return l.roleLauncher.Resume(ctx, e, msg)
}

func TestNudgePassesOnTheCurrentReadLimit(t *testing.T) {
	for _, source := range []string{"before caller records", "previously wider"} {
		t.Run(source, func(t *testing.T) {
			opts := testNudgeOptions(t.TempDir())
			opts.Getenv = policyEnv(t, map[string]string{"read": role.ReadWorktree})
			conversation, dir := "before", t.TempDir()
			row := nudgeTestRow(testCallerID, "codex", &registry.ContinuationRef{Kind: "conversation", ID: &conversation, Scope: envelope.ScopeAnySession}, &dir)
			row.FenceRequest = DefaultAskRequest()
			if source == "previously wider" {
				row.Grant = role.UnstatedLimits()
			}
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			launcher := &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: true}
			opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return launcher, model, effort, nil
			}
			if _, err := Nudge(context.Background(), row.EngagementID, "follow up", opts); err != nil {
				t.Fatal(err)
			}
			if !launcher.limited || launcher.caller.ID != row.EngagementID || launcher.caller.Limits["read"] != role.ReadWorktree {
				t.Fatalf("resumed with read limit %v, passed on %+v", launcher.limited, launcher.caller)
			}
		})
	}
}
