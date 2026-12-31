package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestAPassedProgramIsKeptForTheNextFailure(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(func() {
		if err := agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(home, "data", "seats")}); err != nil {
			t.Error(err)
		}
	})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	getenv := func(name string) string { return map[string]string{"HOME": home}[name] }
	old := CheckedProgram{Install: "old", Version: "1.0.0", Program: self, Results: filepath.Join(home, "data", "checks"), Getenv: getenv, Stderr: &stderr}
	pass := func() error { return nil }
	var k KeptCopy
	if err := k.Checked("claude", old, pass); err != nil {
		t.Fatal(err)
	}
	k.FinishKeeping()
	if stderr.Len() != 0 || k.CheckProblem() != nil {
		t.Fatalf("stderr %q, problem %v", &stderr, k.CheckProblem())
	}

	updated, problem := old, &selfcheck.Problem{Verdict: selfcheck.Fail, Limit: selfcheck.Network, Seat: "claude"}
	updated.Install, updated.Version = "new", "2.0.0"
	fail := func() error { return problem }
	var other KeptCopy
	if err := other.Checked("claude", updated, func() error { return errors.New("no disk") }); err == nil || other.CheckProblem() != nil {
		t.Errorf("err %v, problem %v; only a check's own answer may switch programs", err, other.CheckProblem())
	}
	var next KeptCopy
	if err := next.Checked("claude", updated, fail); err == nil || next.CheckProblem() != problem || problem.Version != "2.0.0" {
		t.Fatalf("err %v, problem %+v", err, next.CheckProblem())
	}
	version, err := next.UseKept()
	if err != nil || version != "1.0.0" || next.CheckProblem() != nil {
		t.Fatalf("version %q, err %v", version, err)
	}
	if got := next.Command("claude", getenv); got != next.Program() || !strings.HasPrefix(got, filepath.Join(home, "data", "seats", "claude")) {
		t.Errorf("the kept copy is not what runs: %s", got)
	}
	if err := next.Checked("claude", old, fail); err == nil {
		t.Fatal("the kept copy skipped its own check")
	}
	if _, err := next.UseKept(); !errors.Is(err, seatstore.ErrNoKept) {
		t.Errorf("a kept copy fell back again: %v", err)
	}

	session := old
	session.FromSession, session.Install = true, "third"
	var follow KeptCopy
	if err := follow.Checked("claude", session, pass); err != nil {
		t.Fatal(err)
	}
	follow.FinishKeeping()
	if entries, _, err := (&seatstore.Store{Root: filepath.Join(home, "data", "seats")}).List("claude"); err != nil || len(entries) != 1 {
		t.Errorf("a follow-up's own program was kept: %d entries, %v", len(entries), err)
	}
}

func TestPeerSaysOnceThatCodexIsSavedElsewhere(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	env := map[string]string{"HOME": home}
	getenv := func(name string) string { return env[name] }
	t.Cleanup(func() {
		for _, root := range []string{home, data} {
			if err := agyfreeze.TeardownTree(agyfreeze.TreePin{Root: root}); err != nil {
				t.Error(err)
			}
		}
	})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(install string) string {
		t.Helper()
		store, err := seatstore.Open(getenv)
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		var k KeptCopy
		p := CheckedProgram{Install: install, Version: "1.0.0", Program: self, Results: filepath.Join(filepath.Dir(store.Root), "checks"), Getenv: getenv, Stderr: &stderr}
		if err := k.Checked("codex", p, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		k.FinishKeeping()
		return stderr.String()
	}
	if got := run("one"); got != "" {
		t.Fatalf("in the usual place: %s", got)
	}
	usual, err := seatstore.Open(getenv)
	if err != nil {
		t.Fatal(err)
	}
	env["XDG_DATA_HOME"] = data
	want := fmt.Sprintf("peer: Codex's saved copy is now in %s, because XDG_DATA_HOME is set. `peer seat gc` deletes older ones in %s once they aren't needed\n",
		filepath.Join(data, "peerrobots", "seats", "codex"), filepath.Join(usual.Root, "codex"))
	if got := run("one"); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := run("two"); got != "" {
		t.Errorf("said again: %s", got)
	}
}

func TestAStoppedCheckHasOneCode(t *testing.T) {
	for verdict, retry := range map[selfcheck.Verdict]bool{selfcheck.Fail: false, selfcheck.CantFinish: true} {
		env := MarkCheckFailed(&envelope.Envelope{Error: &envelope.Error{Code: "other"}}, errors.Join(&selfcheck.Problem{Verdict: verdict}))
		if env.Error.Code != CodeLimitCheckFailed || env.Error.Retryable == nil || *env.Error.Retryable != retry || !env.Error.ProviderNotStarted {
			t.Errorf("%v: %+v", verdict, env.Error)
		}
	}
	if env := MarkCheckFailed(&envelope.Envelope{Error: &envelope.Error{Code: "other"}}, errors.New("x")); env.Error.Code != "other" || env.Error.ProviderNotStarted || env.LimitCheck != nil {
		t.Errorf("another error was marked: %+v", env.Error)
	}
}

func TestEachStopMessageAndItsJSON(t *testing.T) {
	for limit, broke := range map[selfcheck.Limit]string{
		selfcheck.Files:       "didn't keep this job away from your other files",
		selfcheck.Writes:      "didn't keep this job from changing files outside its folder",
		selfcheck.Network:     "didn't keep this job off the network",
		selfcheck.Services:    "didn't keep this job away from your other programs",
		selfcheck.Environment: "didn't keep saved secrets from this job",
		selfcheck.Programs:    "started programs that peer doesn't allow",
		"":                    "let this job do something it shouldn't",
	} {
		for verdict, want := range map[selfcheck.Verdict]string{
			selfcheck.Fail:       "peer did not start this job because, in a test just before it, Codex 0.180.0 " + broke + " (why). Use another agent, or update peer",
			selfcheck.CantFinish: "peer did not start this job because it couldn't finish checking Codex 0.180.0 (why). Run it again, and use another agent if it keeps happening",
		} {
			stop := &selfcheck.Problem{Verdict: verdict, Limit: limit, Why: "why", Seat: "codex", Version: "0.180.0"}
			env := MarkCheckFailed(&envelope.Envelope{Error: &envelope.Error{Message: stop.Error()}}, stop)
			if got, want := *env.LimitCheck, (envelope.LimitCheck{Verdict: verdict.String(), Limit: string(limit), InstalledVersion: "0.180.0"}); got != want {
				t.Errorf("limit_check %+v, want %+v", got, want)
			}
			raw, err := json.Marshal(env.Error)
			if json := fmt.Sprintf(`{"code":"limit_check_failed","message":%q,"retryable":%t}`, want, verdict != selfcheck.Fail); err != nil || string(raw) != json {
				t.Errorf("got  %s, %v\nwant %s", raw, err, json)
			}
		}
	}
}
