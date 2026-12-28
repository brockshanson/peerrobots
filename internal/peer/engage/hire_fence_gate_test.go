package engage

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type driftedGemini struct {
	fakeLauncher
	invokes int
	warning string
	version string
}

func (d *driftedGemini) UntestedVersionWarning() string { return d.warning }

func (d *driftedGemini) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	d.invokes++
	return d.fakeLauncher.Resume(ctx, e, msg)
}

func (d *driftedGemini) Fence(req fence.Request) (fence.Profile, error) {
	version := d.version
	if version == "" {
		version = "1.5.18"
	}
	return fence.Grant(req, gemini.DeriveCeiling(version, "darwin", gemini.FenceCheck{Verified: true}))
}

func (d *driftedGemini) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	d.invokes++
	return d.fakeLauncher.Invoke(ctx, e, brief)
}

func TestHireRefusesASeatWhoseFenceCollapsedOnVersionDrift(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.Seat = "gemini"
	l := &driftedGemini{fakeLauncher: fakeLauncher{seat: "gemini"}}
	res, err := Hire(context.Background(), opts, l)
	if err != nil {
		t.Fatal(err)
	}
	if l.invokes != 0 || len(res.Voices) != 1 || !res.Voices[0].Refused {
		t.Fatalf("drifted seat was started: invokes=%d voices=%+v", l.invokes, res.Voices)
	}
	env := res.Voices[0].Envelope
	if env == nil || env.Error == nil || env.Error.Code != "fence_unenforced" {
		t.Fatalf("refusal envelope %+v", env)
	}
	for _, want := range []string{"1.5.18", "1.6.4", "can't be write-limited", "--unfenced --confirm-unfenced"} {
		if !strings.Contains(env.Error.Message, want) {
			t.Fatalf("refusal does not name %q: %s", want, env.Error.Message)
		}
	}
	row, err := registry.Load(opts.RegistryRoot, res.Voices[0].EngagementID)
	if err != nil || row.FenceBasis != fence.BasisRefusedCeiling {
		t.Fatalf("row %+v %v", row, err)
	}
}

func TestHireRunsADriftedSeatOnlyWhenUnfenced(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	opts.Seat = "gemini"
	opts.Unfenced, opts.UnfencedConfirmed = true, true
	l := &driftedGemini{fakeLauncher: fakeLauncher{seat: "gemini", invokeEnv: successEnvelope(t)}}
	res, err := Hire(context.Background(), opts, l)
	if err != nil {
		t.Fatal(err)
	}
	if l.invokes != 1 || res.Voices[0].Refused {
		t.Fatalf("--unfenced did not start the seat: invokes=%d %+v", l.invokes, res.Voices[0])
	}
	row, err := registry.Load(opts.RegistryRoot, res.Voices[0].EngagementID)
	if err != nil || row.Fence[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("row must record the unenforced fs slat: %+v %v", row, err)
	}
}

func TestAskRefusesASeatWhoseFenceCollapsedOnVersionDrift(t *testing.T) {
	opts := testOpts(t, "review this")
	opts.Seat = "gemini"
	l := &driftedGemini{fakeLauncher: fakeLauncher{seat: "gemini"}}
	res, err := Ask(context.Background(), opts, l)
	if err != nil {
		t.Fatal(err)
	}
	if l.invokes != 0 || !res.Refused || res.Envelope.Error == nil || res.Envelope.Error.Code != "fence_unenforced" {
		t.Fatalf("drifted seat was asked: invokes=%d %+v", l.invokes, res.Envelope)
	}
	for _, want := range []string{"1.5.18", "1.6.4", "can't be write-limited", "--unfenced --confirm-unfenced"} {
		if !strings.Contains(res.Envelope.Error.Message, want) {
			t.Fatalf("refusal does not name %q: %s", want, res.Envelope.Error.Message)
		}
	}
}

func TestAskRunsADriftedSeatOnlyWhenUnfenced(t *testing.T) {
	opts := testOpts(t, "review this")
	opts.Seat = "gemini"
	opts.Unfenced = true
	l := &driftedGemini{fakeLauncher: fakeLauncher{seat: "gemini", invokeEnv: successEnvelope(t)}}
	res, err := Ask(context.Background(), opts, l)
	if err != nil || res.Refused || l.invokes != 1 {
		t.Fatalf("unfenced ask did not run: invokes=%d %+v %v", l.invokes, res, err)
	}
}

func TestUntestedVersionStartsAskAndHireWithoutAFlag(t *testing.T) {
	l := &driftedGemini{warning: "not tested", fakeLauncher: fakeLauncher{seat: "gemini", invokeEnv: successEnvelope(t)}}
	opts := testOpts(t, "review this")
	opts.Seat = "gemini"
	res, err := Ask(context.Background(), opts, l)
	if err != nil || res.Refused || l.invokes != 1 || res.Envelope.Fence[fence.SlatFS].Enforcement != fence.Honor {
		t.Fatalf("ask: invokes=%d %+v %v", l.invokes, res, err)
	}
	l = &driftedGemini{warning: "not tested", fakeLauncher: fakeLauncher{seat: "gemini", invokeEnv: successEnvelope(t)}}
	hopts := testHireOpts(t, gitTestRepo(t))
	hopts.Seat = "gemini"
	hired, err := Hire(context.Background(), hopts, l)
	if err != nil || l.invokes != 1 || hired.Voices[0].Refused {
		t.Fatalf("hire: invokes=%d %+v %v", l.invokes, hired, err)
	}
}

func TestNudgeAppliesTheRuleItsEngagementStartedUnder(t *testing.T) {
	gap := func(version string) fence.Profile {
		p, err := (&driftedGemini{version: version}).Fence(DefaultAskRequest())
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		name, verb string
		started    fence.Profile
		warning    string
		runs       bool
	}{
		{"ask, tested then not", "ask", completeNudgeFence(), "", false},
		{"hire, tested then not", "hire", completeNudgeFence(), "", false},
		{"ask, untested version may run", "ask", completeNudgeFence(), "not tested", true},
		{"hire, untested version may run", "hire", completeNudgeFence(), "not tested", true},
		{"the gap --unfenced accepted", "ask", gap("1.5.18"), "", true},
		{"a different gap", "ask", gap("1.5.17"), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := testNudgeOptions(t.TempDir())
			id, dir := "session-before", t.TempDir()
			row := nudgeTestRow("eng_nudge_fence", "gemini", &registry.ContinuationRef{Kind: "session", ID: &id, Scope: envelope.ScopeAnySession}, nil)
			row.Verb, row.State, row.Fence, row.FenceRequest = tc.verb, registry.StateIdle, tc.started, DefaultAskRequest()
			if tc.verb == "hire" {
				opts.RepoRoot = gitTestRepo(t)
				dir = filepath.Join(dir, "lane")
				gitOutputForHarvest(t, opts.RepoRoot, "worktree", "add", "-q", "--detach", dir)
				row.Workdir, row.FenceRequest = &dir, defaultHireRequest()
			}
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			l := &driftedGemini{warning: tc.warning, fakeLauncher: fakeLauncher{seat: "gemini"}}
			opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
				return l, row.ModelRequested, "", nil
			}
			_, err := Nudge(context.Background(), row.EngagementID, "more", opts)
			if tc.runs {
				if l.invokes != 1 {
					t.Fatalf("nudge did not run: %v", err)
				}
				return
			}
			var refused *NudgeNotStartedError
			if !errors.As(err, &refused) || refused.Code != "fence_unenforced" || l.invokes != 0 {
				t.Fatalf("invokes=%d err=%v", l.invokes, err)
			}
			if strings.Contains(refused.Message, "--unfenced") || !strings.Contains(refused.Message, "start a new peer ask") {
				t.Fatalf("nudge has no such flag, or no way on: %s", refused.Message)
			}
			after, err := registry.Load(opts.RegistryRoot, row.EngagementID)
			if err != nil || after.State != registry.StateIdle || after.Turns != row.Turns {
				t.Fatalf("a refused nudge changed the row: %+v %v", after, err)
			}
		})
	}
}

func TestNudgeUsesTheSeatTableOfItsVerb(t *testing.T) {
	opts := testNudgeOptions(t.TempDir())
	id, dir := "session-before", t.TempDir()
	row := nudgeTestRow("eng_nudge_table", "claude", &registry.ContinuationRef{Kind: "session", ID: &id, Scope: envelope.ScopeAnySession}, nil)
	row.Verb, row.State, row.Workdir = "hire", registry.StateIdle, &dir
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatal(err)
	}
	opts.ResolveLauncher = nil
	if _, err := Nudge(context.Background(), row.EngagementID, "more", opts); err == nil || !strings.Contains(err.Error(), "claude is ask-only") {
		t.Fatalf("a hire was resumed from the ask table: %v", err)
	}
}

func TestOnlyCodexRefusesAnUntestedVersion(t *testing.T) {
	for _, seat := range []string{"codex", "claude", "copilot", "gemini"} {
		l, _, _, err := askseat.ResolveLauncher(seat, "", "", func(string) string { return "" }, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := l.(driver.UntestedVersionWarner); ok != (seat != "codex") {
			t.Fatalf("%s starts on an untested version: %t", seat, ok)
		}
	}
}
