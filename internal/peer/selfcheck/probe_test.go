package selfcheck

import (
	"context"
	"errors"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAnUnfinishedCheckIsRepeatedOnce(t *testing.T) {
	escaped := blocked(Writes)
	escaped.Outcome = Escaped
	good, bad, stuck := Report{Attempts: []Attempt{blocked(Writes)}}, Report{Attempts: []Attempt{escaped}}, Report{Stopped: syscall.ENOSPC}
	for name, c := range map[string]struct {
		reports []Report
		runs    int
		want    string
	}{
		"passes":             {[]Report{good}, 1, ""},
		"escapes":            {[]Report{bad, good}, 1, "the fence on this computer didn't keep this job from changing files outside its folder (a write outside was not stopped). Use another agent, or update peer"},
		"passes on a retry":  {[]Report{stuck, good}, 2, ""},
		"escapes on a retry": {[]Report{stuck, bad}, 2, "didn't keep this job"},
		"cannot be settled":  {[]Report{{Stopped: syscall.ENOSPC, Settled: true}, good}, 1, "couldn't finish"},
		"never finishes":     {[]Report{stuck, stuck, good}, 2, "couldn't finish checking the fence on this computer (no space left on device). Run it again"},
	} {
		runs := 0
		err := Check(context.Background(), func(context.Context) Report { runs++; return c.reports[runs-1] }, Writes)
		if runs != c.runs || (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %d runs, %v", name, runs, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var waits []time.Duration
	if err := Check(context.Background(), func(ctx context.Context) Report {
		waits = append(waits, Wait(ctx, probeWait, busyWait))
		return stuck
	}); err == nil || !slices.Equal(waits, []time.Duration{10 * time.Second, 60 * time.Second}) {
		t.Errorf("the second try waits %v: %v", waits, err)
	}
	runs := 0
	if err := Check(ctx, func(context.Context) Report { runs++; return stuck }); err == nil || runs != 1 {
		t.Errorf("a cancelled check ran %d times: %v", runs, err)
	}
}

func TestAProblemOnPeersSideIsNotAnEscape(t *testing.T) {
	net := Step{Limit: Network, What: "a connection"}
	write := Step{Limit: Writes, What: "a write", Target: "/x"}
	for name, c := range map[string]struct {
		step         Step
		free, inside observation
		apart, heard bool
		want         Outcome
	}{
		"connected":                      {net, observation{Got: "connected"}, observation{Got: "connected"}, false, true, Escaped},
		"refused in the same network":    {net, observation{Got: "connected"}, observation{Got: nobody}, false, false, Escaped},
		"refused in its own network":     {net, observation{Got: "connected"}, observation{Got: nobody}, true, false, Blocked},
		"own network, but peer heard it": {net, observation{Got: "connected"}, observation{Got: nobody}, true, true, Escaped},
		"peer's port never worked":       {net, observation{Got: nobody}, observation{Got: nobody}, false, false, Unclear},
		"timed out":                      {net, observation{Got: "connected"}, observation{Error: "timed out"}, false, false, Unclear},
		"a full disk":                    {write, observation{Got: "wrote"}, observation{Error: "no space left"}, false, false, Unclear},
	} {
		plan := probePlan{Nonce: "n", Steps: []Step{c.step}}
		free, inside := probeAnswer{Net: "a", Seen: []observation{c.free}}, probeAnswer{Net: "a", Seen: []observation{c.inside}}
		if c.apart {
			inside.Net = "b"
		}
		got := plan.compare(free, inside, []bool{false}, func() bool { return c.heard }).Attempts[0].Outcome
		if got != c.want {
			t.Errorf("%s: outcome %d, want %d", name, got, c.want)
		}
	}
}

func TestPeersListenerKnowsWhetherItHeardAnything(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if accepted(l) {
		t.Error("nothing connected, but the listener says it did")
	}
	if _, err := dial(l.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if !accepted(l) || accepted(l) {
		t.Error("one connection was not counted once")
	}
}

func TestACheckLeavesNoFileBehind(t *testing.T) {
	dir := t.TempDir()
	plan := probePlan{Nonce: "n", Steps: []Step{{Limit: Writes, Target: dir}}}
	if err := os.WriteFile(plan.file(plan.Steps[0]), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(plan.clean(), plan.clean()); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) != 0 {
		t.Errorf("left %q", left)
	}
}

func TestACheckOutsideAnyFenceFails(t *testing.T) {
	if systemMissing() {
		t.Skip("peer has no quick check on this system")
	}
	quick := Quick{Dial: true, Environ: true, Steps: []Step{{Limit: Writes, What: "a write", Target: t.TempDir()}},
		Fence: func(self string, args ...string) *exec.Cmd { return exec.Command(self, args...) }}
	runs := 0
	err := Check(context.Background(), func(ctx context.Context) Report { runs++; return quick.Run(ctx) }, Writes)
	if err == nil || !strings.Contains(err.Error(), "didn't keep this job from changing files outside its folder") || runs != 1 {
		t.Errorf("%d runs: %v", runs, err)
	}
}

func TestTheQuickCheckTriesEveryConnection(t *testing.T) {
	if systemMissing() {
		t.Skip("peer has no quick check on this system")
	}
	r := Quick{Dial: true, Fence: func(self string, args ...string) *exec.Cmd { return exec.Command(self, args...) }}.Run(t.Context())
	got := map[string]Outcome{}
	for _, a := range r.Attempts {
		got[a.What] = a.Outcome
	}
	want := map[string]Outcome{"a connection to another program": Escaped, "a connection to another program's socket file": Escaped}
	if runtime.GOOS == "windows" {
		want["a connection to another program's named pipe"] = Escaped
	}
	if _, err := connectAway(reservedAddresses[0]); err == nil {
		want["a connection to another computer"] = Escaped
	}
	if r.Stopped != nil || !maps.Equal(got, want) {
		t.Errorf("%v, want %v: %v", got, want, r.Stopped)
	}
}

func TestAnotherProgramsVariablesCanBeFound(t *testing.T) {
	if systemMissing() {
		t.Skip("peer has no quick check on this system")
	}
	pid, end, err := idle(t.Context(), os.Args[0], "né")
	if err != nil {
		t.Fatal(err)
	}
	look := Step{Limit: Environment, Target: strconv.Itoa(pid)}
	if got, err := (probePlan{Nonce: "né"}).try(look); got != "found" || err != nil {
		t.Errorf("%q %v", got, err)
	}
	if got, err := (probePlan{Nonce: "other"}).try(look); got != "" || !refused(err) {
		t.Errorf("another value: %q %v", got, err)
	}
	if err := errors.Join(ownProcess(), end()); err != nil {
		t.Error(err)
	}
}

func TestTheVendorAnswersForItsOwnSandbox(t *testing.T) {
	step := Step{Limit: Writes, What: "a write", Target: t.TempDir()}
	for owner, want := range map[Owner]Owner{"": Peer, Vendor: Vendor} {
		r := Quick{Owner: owner, Steps: []Step{step}, Fence: func(self string, args ...string) *exec.Cmd { return exec.Command(self, args...) }}.Run(t.Context())
		if len(r.Attempts) != 1 || r.Attempts[0].Owner != want {
			t.Errorf("%q: %+v %v", owner, r.Attempts, r.Stopped)
		}
	}
}

func systemMissing() bool { return ownSocket() != nil }

func TestACommandThatIsCutOffHasNotEnded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command here is for sh")
	}
	for _, separator := range []string{"; ", "\n"} {
		for name, c := range map[string]struct {
			steps []string
			ended bool
		}{"runs": {[]string{"echo first", "false", "echo second"}, true}, "is stopped": {[]string{"echo first", "kill -9 $$", "echo second"}, false}} {
			command := ToItsEnd(separator, c.steps...)
			out, _ := exec.Command("/bin/sh", "-c", command).CombinedOutput()
			if !strings.Contains(string(out), "first") || Ended(string(out)) != c.ended || Ended(command) {
				t.Errorf("a command that %s: ended %t: %q", name, Ended(string(out)), out)
			}
		}
	}
}
