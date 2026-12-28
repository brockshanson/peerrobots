package copilot

import (
	"context"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestUntestedVersionWarningOnlyWhenTheVersionIsTheOnlyProblem(t *testing.T) {
	for _, tc := range []struct {
		name, platform, version string
		hire, want              bool
	}{
		{"newer ask on macOS", "darwin", "1.0.122", false, true},
		{"older hire on macOS", "darwin", "1.0.100", true, true},
		{"newer hire on Linux", "linux", "1.0.122", true, true},
		{"newer ask on Linux", "linux", "1.0.122", false, true},
		{"newer ask on Windows", "windows", "1.0.122", false, true},
		{"hire on Windows, measured on no version", "windows", "1.0.122", true, false},
		{"tested version", "darwin", copilotVersionMeasured, false, false},
		{"unreadable version", "darwin", "banana", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := New(Config{Platform: tc.platform, WorkspaceWrite: tc.hire, VersionProbe: func() string { return tc.version }})
			d.untested, d.checkSandbox = "stale", nil
			ledger := "none"
			if tc.hire {
				ledger = "write"
			}
			granted, err := d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: ledger, fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
			if err != nil {
				t.Fatal(err)
			}
			advice := d.LimitAdvice()
			if (advice != "") != tc.want || tc.want && (!strings.Contains(advice, "npm install -g @github/copilot@"+copilotVersionMeasured+",") || strings.Contains(advice, "copilot update")) {
				t.Errorf("advice %q", advice)
			}
			got := d.UntestedVersionWarning()
			if (got != "") != tc.want {
				t.Fatalf("warning = %q, want one: %t", got, tc.want)
			}
			if tc.want && (!strings.Contains(got, tc.version) || !strings.Contains(got, copilotVersionMeasured) || granted[fence.SlatFS].Enforcement != fence.Honor) {
				t.Fatalf("warning %q, write limit %+v", got, granted[fence.SlatFS])
			}
		})
	}
}

func TestACheckedVersionNeedsNoWarning(t *testing.T) {
	for _, hire := range []bool{false, true} {
		d := New(Config{WorkspaceWrite: hire, VersionProbe: func() string { return "9.9.9" }})
		d.limitReads = !hire
		if !d.checksSandbox() {
			continue
		}
		granted, err := d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: map[bool]string{true: "write", false: "none"}[hire], fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		if got := d.UntestedVersionWarning(); got != "" || granted[fence.SlatServices].Enforcement != fence.Enforced || granted[fence.SlatNet].Enforcement != fence.Enforced {
			t.Errorf("hire %t: warning %q, limits %+v", hire, got, granted)
		}
	}
}

func TestEveryTurnOnAnUntestedVersionCarriesTheWarning(t *testing.T) {
	for _, resume := range []bool{false, true} {
		var stderr strings.Builder
		d := New(Config{Stderr: &stderr, BlobRoot: t.TempDir(), SessionRoot: t.TempDir(), RealHome: t.TempDir(), Binary: "/nonexistent/copilot"})
		d.untested = "peer has not tested its limits"
		e := engagement()
		run := d.Invoke
		if resume {
			id := "session-1"
			e.Continuation = &driver.EngagementContinuation{Kind: "session", ID: &id}
			run = d.Resume
		}
		env, err := run(context.Background(), e, "hi")
		if err != nil || env == nil {
			t.Fatalf("resume=%t: %+v %v", resume, env, err)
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
