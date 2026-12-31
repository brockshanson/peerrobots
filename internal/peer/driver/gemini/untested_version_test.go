package gemini

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestUntestedVersionWarningOnlyWhenTheVersionIsTheOnlyProblem(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("no agy version is measured here")
	}
	pin := agyPinFor(runtime.GOOS)
	other := bumpPatchForTest(pin)
	for _, tc := range []struct {
		name, version string
		verdict       fenceVerdict
		want          bool
	}{
		{"newer version", other, fenceVerdict{Verified: true}, true},
		{"older version", "1.0.1", fenceVerdict{Verified: true}, true},
		{"tested version", pin, fenceVerdict{Verified: true}, false},
		{"no version", "", fenceVerdict{Verified: true}, false},
		{"unreadable version", "banana", fenceVerdict{Verified: true}, false},
		{"failed sandbox check", other, fenceVerdict{Reason: "the check failed"}, false},
		{"worktree in a temp folder", other, fenceVerdict{Reason: WorktreeInTempDir + " x"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetAgyVersionCache(t)
			d := newTestDriver(Config{VersionProbe: func() string { return tc.version }, Getenv: func(key string) string {
				if key == agyBinEnv {
					exe, _ := os.Executable()
					return exe
				}
				return ""
			}})
			d.cfg.checkJob = nil
			d.lastFence, d.lastFenceSet = tc.verdict, true
			d.untested = "stale"
			granted, err := d.Fence(fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
			if err != nil {
				t.Fatal(err)
			}
			got := d.UntestedVersionWarning()
			advice := d.LimitAdvice()
			fix, wrong := "Run agy update", "newer peer"
			if tc.name == "newer version" {
				fix, wrong = "Use another agent, or look for a newer peer release", "agy update"
			}
			if (advice != "") != tc.want || tc.want && (!strings.Contains(advice, fix) || !strings.Contains(advice, "tested its sandbox on "+pin) || strings.Contains(advice, wrong)) {
				t.Errorf("advice %q", advice)
			}
			if (got != "") != tc.want {
				t.Fatalf("warning = %q, want one: %t", got, tc.want)
			}
			if !tc.want {
				return
			}
			if !strings.Contains(got, tc.version) || !strings.Contains(got, pin) {
				t.Fatalf("the warning must name both versions: %q", got)
			}
			for _, slat := range fence.AllSlats {
				if granted[slat].Enforcement != fence.Honor {
					t.Fatalf("%s reads %q on an untested version", slat, granted[slat].Enforcement)
				}
			}
		})
	}
}

func TestEveryTurnOnAnUntestedVersionCarriesTheWarning(t *testing.T) {
	workdir, err := os.MkdirTemp(".", "untested-version-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(workdir) })
	for _, resume := range []bool{false, true} {
		var stderr bytes.Buffer
		runner := &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"ok"}`)}
		d := newTestDriver(Config{Runner: runner, BlobRoot: t.TempDir(), Stderr: &stderr})
		d.cfg.checkJob = nil
		d.lastSeatVersion = bumpPatchForTest(agyPinFor(runtime.GOOS))
		e := testEngagement()
		run := d.Invoke
		if resume {
			e, run = resumeEngagement(), d.Resume
		}
		e.Workdir = &workdir
		env, err := run(context.Background(), e, "hi")
		if err != nil || env.Status != envelope.StatusSuccess {
			t.Fatalf("resume=%t: %+v %v", resume, env, err)
		}
		if !d.lastFence.Verified {
			t.Skipf("this host cannot verify the fence: %s", d.lastFence.Reason)
		}
		n := 0
		for _, w := range env.Warnings {
			if w.Code == envelope.WarningCodeSeatVersionUntested {
				n++
			}
		}
		if n != 1 || strings.Count(stderr.String(), "peer: warning: peer has not tested") != 1 {
			t.Fatalf("resume=%t: warnings=%+v stderr=%q", resume, env.Warnings, stderr.String())
		}
	}
}

func TestAPassedCheckStandsInForATestedVersion(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("peer does not check agy here")
	}
	oldProbe := linuxBwrapProber
	linuxBwrapProber = func() usernsProbe { return usernsProbe{Ran: true, OK: true} }
	t.Cleanup(func() { linuxBwrapProber = oldProbe })
	pin := agyPinFor(runtime.GOOS)
	ask := fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	grant := func(version string, checked bool) (fence.Profile, *Driver) {
		resetAgyVersionCache(t)
		exe, _ := os.Executable()
		d := newTestDriver(Config{VersionProbe: func() string { return version }, Getenv: func(key string) string { return map[string]string{agyBinEnv: exe}[key] }})
		if !checked {
			d.cfg.checkJob = nil
		}
		d.jobFence = true
		d.lastFence, d.lastFenceSet = fenceVerdict{Verified: true}, true
		granted, err := d.Fence(ask)
		if err != nil {
			t.Fatal(err)
		}
		return granted, d
	}
	want, _ := grant(pin, true)
	other := bumpPatchForTest(pin)
	got, d := grant(other, true)
	if w := d.UntestedVersionWarning(); w != "" {
		t.Errorf("a version that peer checks is called untested: %s", w)
	}
	for _, slat := range fence.AllSlats {
		if got[slat].Enforcement != want[slat].Enforcement {
			t.Errorf("%s: %s on a checked version, %s on the tested one", slat, got[slat].Enforcement, want[slat].Enforcement)
		}
		if want[slat].Enforcement != fence.Honor && !strings.Contains(*got[slat].Detail, "peer tests agy "+other) {
			t.Errorf("%s doesn't say which version was measured: %s", slat, *got[slat].Detail)
		}
	}
	if _, d := grant(other, false); d.UntestedVersionWarning() == "" {
		t.Error("a version that nothing checks has no warning")
	}
}
