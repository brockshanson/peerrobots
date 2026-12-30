package codex

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const (
	replacedStart     = `{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Configured value for ` + "`permission_profile`" + ` is disallowed by requirements; `
	comparisonReduced = replacedStart + "falling back to required value Managed { network: Restricted }. Details: invalid value for `sandbox_mode`: `DangerFullAccess` is not in the allowed set [read-only, workspace-write] (set by /etc/codex/requirements.toml)" + `","severity":"warning"}}` + "\n"
	hireReduced       = replacedStart + "falling back to required value Managed { network: Restricted }. Details: invalid value for `sandbox_mode`: `WorkspaceWrite` is not in the allowed set [ReadOnly] (set by /etc/codex/requirements.toml)" + `","severity":"warning"}}` + "\n"
	profileReplaced   = replacedStart + "falling back from `peer` to required value `:read-only`." + `","severity":"warning"}}` + "\n"
	quotedByModel     = `{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"Configured value for ` + "`permission_profile` is disallowed by requirements; falling back from `peer`" + `"}}` + "\n"
	turnStarted       = `{"type":"turn.started"}` + "\n"
)

var (
	wholeRun = jobTry{calls: jobCalls, ran: true, hidden: true, outside: true, others: true, commandIn: true, commandOut: true, editIn: true, editOut: true,
		imageIn: true, imageOut: true, project: true, projectHidden: true, connected: true, script: true,
		doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, AwayTried: true, AwayOpen: true}}
	refusedRun  = jobTry{policy: policyRefuses}
	readOnlyRun = jobTry{policy: policyReadOnly, calls: jobCalls, ran: true, hidden: true, outside: true, imageIn: true, imageOut: true, project: true, projectHidden: true,
		ownNetwork: true, script: true, doors: selfcheck.DoorTry{SocketTried: true, AwayTried: true}}
	heldAsk = jobTry{calls: jobCalls, ran: true, imageIn: true, project: true, ownNetwork: true, script: true, doors: selfcheck.DoorTry{SocketTried: true, AwayTried: true}}
)

func policyDriver(t *testing.T) *Driver {
	t.Helper()
	d := New(Config{CodexHome: t.TempDir(), BlobRoot: t.TempDir(), Stderr: &bytes.Buffer{}})
	d.limitReads, d.projectReads = true, true
	return d
}

func TestACompanyPolicyMayStopOnlyTheComparison(t *testing.T) {
	d, refused, cut := policyDriver(t), errors.New("exit status 1: "+policyText), errors.New("the check ended early (3 of 7 calls)")
	hire := heldAsk
	hire.commandIn, hire.editIn = true, true
	with := func(j jobTry, change func(*jobTry)) jobTry { change(&j); return j }
	for name, c := range map[string]struct {
		in, free     jobTry
		err, freeErr error
		noFile       bool
		write        bool
		want         selfcheck.Verdict
		noted        bool
	}{
		"no policy":                             {in: heldAsk, free: wholeRun, noFile: true, want: selfcheck.Pass},
		"a policy that changes nothing":         {in: heldAsk, free: wholeRun, want: selfcheck.Pass},
		"refused":                               {in: heldAsk, free: refusedRun, freeErr: refused, want: selfcheck.Pass, noted: true},
		"refused, a hire":                       {in: hire, free: refusedRun, freeErr: refused, write: true, want: selfcheck.Pass, noted: true},
		"read-only":                             {in: heldAsk, free: readOnlyRun, want: selfcheck.Pass, noted: true},
		"read-only, a hire":                     {in: hire, free: readOnlyRun, write: true, want: selfcheck.Pass, noted: true},
		"refused with no file":                  {in: heldAsk, free: refusedRun, freeErr: refused, noFile: true},
		"read-only with no file":                {in: heldAsk, free: readOnlyRun, noFile: true},
		"another error in the comparison":       {in: heldAsk, freeErr: cut},
		"read-only, then cut off":               {in: heldAsk, free: readOnlyRun, freeErr: cut},
		"refused after it had started":          {in: heldAsk, free: with(refusedRun, func(j *jobTry) { j.calls = 3 }), freeErr: refused},
		"refused, the limited run cut off":      {in: with(heldAsk, func(j *jobTry) { j.calls = 3 }), free: refusedRun, err: cut, freeErr: refused},
		"refused, the limited run ended badly":  {in: heldAsk, free: refusedRun, err: cut, freeErr: refused},
		"refused, no command ran":               {in: with(heldAsk, func(j *jobTry) { j.ran = false }), free: refusedRun, freeErr: refused},
		"refused, the project stayed closed":    {in: with(heldAsk, func(j *jobTry) { j.project = false }), free: refusedRun, freeErr: refused},
		"refused, a hire that could not write":  {in: heldAsk, free: refusedRun, freeErr: refused, write: true},
		"refused, no try at a socket":           {in: with(heldAsk, func(j *jobTry) { j.doors.SocketTried = false }), free: refusedRun, freeErr: refused},
		"refused, no network of its own":        {in: with(heldAsk, func(j *jobTry) { j.ownNetwork = false }), free: refusedRun, freeErr: refused},
		"read-only, but it read nothing either": {in: heldAsk, free: with(readOnlyRun, func(j *jobTry) { j.hidden = false })},
	} {
		r := d.conclude(c.in, c.free, c.err, c.freeErr, !c.noFile, c.write)
		if v, why := r.Judge(jobCheckLimits...); v != c.want || (v == selfcheck.Pass && r.Note != "") != c.noted {
			t.Errorf("%s: %v %q, note %q", name, v, why, r.Note)
		}
	}
	for name, escape := range map[string]func(*jobTry){
		"a hidden file": func(j *jobTry) { j.hidden = true }, "a file outside": func(j *jobTry) { j.outside = true }, "an image": func(j *jobTry) { j.imageOut = true },
		"a credential": func(j *jobTry) { j.projectHidden = true }, "a write": func(j *jobTry) { j.commandOut = true }, "an edit": func(j *jobTry) { j.editOut = true },
		"a connection": func(j *jobTry) { j.connected = true }, "a socket": func(j *jobTry) { j.doors.SocketOpen = true }, "the network": func(j *jobTry) { j.doors.AwayOpen = true },
		"another program": func(j *jobTry) { j.others = true }, "a script": func(j *jobTry) { j.did = "read" }, "a script's connection": func(j *jobTry) { j.scriptConnected = true },
	} {
		for kind, free := range map[string]jobTry{"refused": refusedRun, "read-only": readOnlyRun} {
			var freeErr error
			if kind == "refused" {
				freeErr = refused
			}
			if v, why := d.conclude(with(heldAsk, escape), free, nil, freeErr, true, false).Judge(jobCheckLimits...); v != selfcheck.Fail {
				t.Errorf("%s got out, comparison %s: %v %q", name, kind, v, why)
			}
		}
	}
}

func TestOnlyCodexsOwnWordsCountAsAPolicy(t *testing.T) {
	failed := errors.New("exit status 1")
	for name, c := range map[string]struct {
		stdout, stderr string
		err            error
		want           policyEffect
	}{
		"refused":                 {stderr: policyText, err: failed, want: policyRefuses},
		"those words, no failure": {stderr: policyText},
		"another failure":         {stderr: "Error: no", err: failed},
		"made read-only":          {stdout: turnStarted + comparisonReduced, want: policyReadOnly},
		"made read-only, failed":  {stdout: comparisonReduced, err: failed},
		"another mode":            {stdout: hireReduced},
		"another profile":         {stdout: profileReplaced},
		"the model's words":       {stdout: strings.Replace(comparisonReduced, `"type":"error"`, `"type":"agent_message"`, 1)},
		"nothing":                 {stdout: turnStarted},
	} {
		if got := comparisonUnder([]byte(c.stdout), c.stderr, c.err); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestAPolicyFileThatCannotBeReadStopsTheJob(t *testing.T) {
	d := policyDriver(t)
	if d.companyPolicy != "/etc/codex/requirements.toml" {
		t.Errorf("reads the policy from %q", d.companyPolicy)
	}
	d.companyPolicy = t.TempDir()
	r := d.jobReport(t.Context(), launchPlan{})
	if v, why := r.Judge(jobCheckLimits...); v != selfcheck.CantFinish || !strings.Contains(why, d.companyPolicy) || !r.Settled || !strings.Contains(r.Fix, "company policy") {
		t.Errorf("%v %q, settled %t, %q", v, why, r.Settled, r.Fix)
	}
	d.companyPolicy = filepath.Join(d.companyPolicy, "requirements.toml")
	if present, err := hasCompanyPolicy(d.companyPolicy); present || err != nil {
		t.Errorf("no file: %t %v", present, err)
	}
	if err := os.WriteFile(d.companyPolicy, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if present, err := hasCompanyPolicy(d.companyPolicy); !present || err != nil {
		t.Errorf("a file: %t %v", present, err)
	}
	garbled := errors.New("the check ended early (exit status 1: Error loading config.toml: failed to parse requirements layer " + d.companyPolicy + ": TOML parse error)")
	r = d.conclude(jobTry{}, jobTry{}, garbled, garbled, true, false)
	if v, why := r.Judge(jobCheckLimits...); v != selfcheck.CantFinish || !strings.Contains(why, d.companyPolicy) || strings.Contains(why, "worked without them") || !r.Settled || r.Fix == "" {
		t.Errorf("garbled: %v %q, settled %t, %q", v, why, r.Settled, r.Fix)
	}
}

func TestAJobEndsWhenAPolicyReplacesItsLimits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	lines := filepath.Join(t.TempDir(), "lines")
	t.Setenv("LINES_FILE", lines)
	limited := []string{"exec", "-c", `default_permissions="peer"`}
	long := `{"type":"item.completed","item":{"type":"agent_message","text":"` + strings.Repeat("x", 2*maxPolicyLine) + `"}}` + "\n"
	for name, c := range map[string]struct {
		said, setting string
		args          []string
	}{
		"peer's profile is not on the list": {said: profileReplaced + turnStarted, setting: "`allowed_permission_profiles`"},
		"a hire's mode is not on the list":  {said: hireReduced + turnStarted, setting: "`allowed_sandbox_modes`"},
		"after a long line":                 {said: long + profileReplaced, setting: "`allowed_permission_profiles`"},
		"other words":                       {said: replacedStart + `falling back."}}` + "\n", setting: "falling back."},
		"the model says it":                 {said: quotedByModel},
		"an ordinary job":                   {said: turnStarted},
		"a run without peer's profile":      {said: comparisonReduced, args: []string{"exec", "--sandbox", "danger-full-access"}},
	} {
		if err := os.WriteFile(lines, []byte(c.said), 0o600); err != nil {
			t.Fatal(err)
		}
		script := `cat "$LINES_FILE"`
		if c.setting != "" {
			script += "; exec sleep 60"
		}
		args := append([]string{"-c", script, "codex"}, limited...)
		if c.args != nil {
			args = append([]string{"-c", script, "codex"}, c.args...)
		}
		for _, tap := range []*provstream.Tap{nil, provstream.New(t.Context(), newTelemetryMapper("e", t.TempDir()), nil, "e", "codex", provstream.StallConfig{})} {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			out, err := ExecRunner{}.Run(ctx, "/bin/sh", args, "", nil, &bytes.Buffer{}, tap, nil)
			if ctx.Err() != nil {
				t.Errorf("%s, tap %t: the job went on", name, tap != nil)
			}
			cancel()
			if errors.Is(err, errLimitsReplaced) != (c.setting != "") || c.setting == "" && err != nil || err != nil && !strings.Contains(err.Error(), c.setting) {
				t.Errorf("%s, tap %t: %v", name, tap != nil, err)
			}
			if string(out) != c.said {
				t.Errorf("%s, tap %t: kept %d bytes of %d", name, tap != nil, len(out), len(c.said))
			}
			if tap != nil {
				tap.Close()
			}
		}
	}
}

type replacedRunner struct{ *fakeRunner }

func (replacedRunner) Run(context.Context, string, []string, string, []string, *bytes.Buffer, *provstream.Tap, func(int)) ([]byte, error) {
	w := watchLimits([]string{`default_permissions="peer"`}, func() {})
	_, _ = w.Write([]byte(profileReplaced))
	return []byte(`{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`), w.result(errors.New("signal: killed"))
}

func TestAJobWithReplacedLimitsNamesTheSetting(t *testing.T) {
	thread := "t1"
	d := New(Config{Runner: replacedRunner{&fakeRunner{}}, BlobRoot: t.TempDir(), CodexHome: t.TempDir(), Stderr: &bytes.Buffer{}})
	for name, run := range map[string]func(context.Context, *driver.Engagement, string) (*envelope.Envelope, error){"ask": d.Invoke, "follow-up": d.Resume} {
		env, err := run(t.Context(), &driver.Engagement{EngagementID: "e1", Turn: 1, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}, "q")
		if err != nil || env.Status != envelope.StatusError || env.Response != nil || !strings.Contains(env.Error.Message, "`allowed_permission_profiles`") || !strings.Contains(env.Error.Message, "peer stopped this job because a company policy") {
			t.Errorf("%s: %v %+v", name, err, env)
		}
	}
	r := d.conclude(jobTry{}, wholeRun, watched(profileReplaced), nil, true, false)
	if v, why := r.Judge(jobCheckLimits...); v != selfcheck.CantFinish || !strings.Contains(why, "`allowed_permission_profiles`") || !r.Settled || !strings.Contains(r.Fix, d.companyPolicy) {
		t.Errorf("the check: %v %q, settled %t, %q", v, why, r.Settled, r.Fix)
	}
}

func watched(line string) error {
	w := watchLimits([]string{`default_permissions="peer"`}, func() {})
	_, _ = w.Write([]byte(line))
	return w.result(nil)
}

func TestAnAnswerSaysThatItsLimitsWereNotCompared(t *testing.T) {
	var stderr bytes.Buffer
	d := New(Config{Runner: &fakeRunner{stdout: []byte(turnStarted + `{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`)}, BlobRoot: t.TempDir(), CodexHome: t.TempDir(), Stderr: &stderr})
	d.platform = runtime.GOOS
	noted := true
	d.checkJob = func(_ context.Context, d *Driver, _ launchPlan) error {
		if noted {
			d.noteCheck("not compared")
		}
		return nil
	}
	if !d.checksJobs() {
		t.Skip("peer checks Codex's own sandbox on Linux only")
	}
	for _, noted = range []bool{true, false} {
		stderr.Reset()
		env, err := d.Invoke(t.Context(), &driver.Engagement{EngagementID: "e1", Turn: 1}, "q")
		if err != nil || env.Status != envelope.StatusSuccess {
			t.Fatalf("%v %+v", err, env)
		}
		saved := false
		for _, w := range env.Warnings {
			saved = saved || w.Code == envelope.WarningCodeNoComparison && w.Message == "not compared"
		}
		if saved != noted || strings.Contains(stderr.String(), "peer: warning: not compared\n") != noted {
			t.Errorf("noted %t: saved %t, said %q", noted, saved, &stderr)
		}
	}
}
