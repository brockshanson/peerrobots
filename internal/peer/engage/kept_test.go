package engage

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

type keptLauncher struct {
	driver.Launcher
	problem *selfcheck.Problem
	useErr  error
	signIn  error
	used    int
}

func (l *keptLauncher) CheckProblem() *selfcheck.Problem { return l.problem }
func (l *keptLauncher) UseKept() (string, error)         { l.used++; return "0.179.0", l.useErr }
func (l *keptLauncher) Program() string                  { return "/kept/codex" }
func (l *keptLauncher) PreflightSignIn(context.Context, *driver.Engagement) error {
	return l.signIn
}

func stopped(notStarted bool) *envelope.Envelope {
	return &envelope.Envelope{Status: envelope.StatusError, Error: &envelope.Error{Code: driver.CodeLimitCheckFailed, Message: "stopped", ProviderNotStarted: notStarted}}
}

func TestAFailedCheckRunsTheJobOnTheKeptCopy(t *testing.T) {
	strong := fence.Profile{fence.SlatFS: {Mode: "readonly", Enforcement: fence.Enforced},
		fence.SlatNet: {Mode: "deny", Enforcement: fence.Honor, SubClaims: []fence.SubClaim{{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Enforced}}}}
	weakFiles := fence.Profile{fence.SlatFS: {Mode: "readonly", Enforcement: fence.Honor}, fence.SlatNet: strong[fence.SlatNet]}
	weakHalf := fence.Profile{fence.SlatFS: strong[fence.SlatFS], fence.SlatNet: {Mode: "deny", Enforcement: fence.Honor, SubClaims: []fence.SubClaim{{Name: fence.SubNetLocal, Mode: "deny", Enforcement: fence.Honor}}}}
	failed := &selfcheck.Problem{Verdict: selfcheck.Fail, Limit: selfcheck.Network, Why: "x", Seat: "codex", Version: "0.180.0"}
	good := &envelope.Envelope{Status: envelope.StatusSuccess}
	for name, c := range map[string]struct {
		problem      *selfcheck.Problem
		useErr       error
		signIn       error
		granted      fence.Profile
		first, again *envelope.Envelope
		runs, used   int
		says, warns  string
		check        string
	}{
		"runs on the copy": {problem: failed, granted: strong, first: stopped(true), again: good, runs: 2, used: 1, warns: "Codex 0.180.0 didn't keep this job off the network, so it ran on 0.179.0.",
			check: `{"verdict":"fail","limit":"network","installed_version":"0.180.0","used_version":"0.179.0"}`},
		"can't finish": {problem: &selfcheck.Problem{Seat: "codex", Version: "0.180.0"}, granted: strong, first: stopped(true), again: good, runs: 2, used: 1, warns: "peer couldn't check Codex 0.180.0, so this ran on 0.179.0.",
			check: `{"verdict":"cant_finish","installed_version":"0.180.0","used_version":"0.179.0"}`},
		"no copy":      {problem: failed, useErr: seatstore.ErrNoKept, granted: strong, first: stopped(true), runs: 1, used: 1, says: "stopped"},
		"damaged copy": {problem: failed, useErr: seatstore.ErrChanged, granted: strong, first: stopped(true), runs: 1, used: 1, says: "could not be used either: the stored copy changed"},
		"weaker files": {problem: failed, granted: weakFiles, first: stopped(true), runs: 1, used: 1, says: "weaker fs limit"},
		"weaker half":  {problem: failed, granted: weakHalf, first: stopped(true), runs: 1, used: 1, says: "weaker net limit"},
		"signed out": {problem: failed, signIn: &driver.SignInError{Code: driver.SignInNotSignedIn, Message: "x"}, granted: strong, first: stopped(true), runs: 1, used: 1,
			says: "stopped. peer kept Codex 0.179.0 to fall back on, but that copy isn't signed in. To use it, run " + shelltext.Run(runtime.GOOS, "/kept/codex") + " in " + shelltext.Terminal(runtime.GOOS) + " and sign in, then try again"},
		"sign-in unknown":    {problem: failed, signIn: &driver.SignInError{Code: driver.SignInTimedOut, Message: "took too long"}, granted: strong, first: stopped(true), runs: 1, used: 1, says: "could not be used either: took too long"},
		"copy fails too":     {problem: failed, granted: strong, first: stopped(true), again: stopped(true), runs: 2, used: 1, says: "did not pass its own check"},
		"other failure":      {granted: strong, first: stopped(true), runs: 1, says: "stopped"},
		"provider had begun": {problem: failed, granted: strong, first: stopped(false), runs: 1, says: "stopped"},
	} {
		t.Run(name, func(t *testing.T) {
			l, runs, stderr := &keptLauncher{problem: c.problem, useErr: c.useErr, signIn: c.signIn}, 0, &bytes.Buffer{}
			if c.again != nil {
				again := *c.again
				c.again = &again
			}
			env, err := runChecked(context.Background(), l, stderr, strong, func() (fence.Profile, error) { return c.granted, nil }, &driver.Engagement{}, func(context.Context) (*envelope.Envelope, error) {
				if runs++; runs == 1 {
					return c.first, nil
				}
				return c.again, nil
			})
			if err != nil || runs != c.runs || l.used != c.used {
				t.Fatalf("err %v, %d runs, copy asked for %d times", err, runs, l.used)
			}
			if c.warns != "" {
				if raw, err := json.Marshal(env); err != nil || !strings.Contains(string(raw), `"warnings":[{"code":"kept_copy_used","message":"`+c.warns+`"}]`) || !strings.Contains(string(raw), `"limit_check":`+c.check) {
					t.Errorf("JSON %s, %v", raw, err)
				}
				if len(env.Warnings) != 1 || env.Warnings[0].Code != envelope.WarningCodeKeptCopyUsed || env.Warnings[0].Message != c.warns || !strings.Contains(stderr.String(), c.warns) {
					t.Errorf("warnings %+v, stderr %q", env.Warnings, stderr)
				}
				return
			}
			if env != c.first || !strings.Contains(env.Error.Message, c.says) || stderr.Len() != 0 {
				t.Errorf("env %+v, stderr %q", env.Error, stderr)
			}
		})
	}
}
