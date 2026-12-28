package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

func TestTTYAndFlagPlansAreIdentical(t *testing.T) {
	isolate(t)
	env := newEnv()
	d, err := setup.Detect(env)
	if err != nil {
		t.Fatalf("detect: %v", err)
	}

	for _, p := range setup.KnownPresets() {
		t.Run(string(p), func(t *testing.T) {
			parsed, err := setup.ParsePreset(string(p))
			if err != nil {
				t.Fatalf("ParsePreset(%q): %v", p, err)
			}
			flagPlan, err := setup.BuildPlan(env, d, parsed)
			if err != nil {
				t.Fatalf("flag BuildPlan: %v", err)
			}

			choice := journeyChoice{Preset: p}
			ttyPlan, err := choice.plan(env, d)
			if err != nil {
				t.Fatalf("tty plan: %v", err)
			}

			if ttyPlan.Digest == "" {
				t.Fatal("plan carries no digest — the freeze did not happen")
			}
			if ttyPlan.Digest != flagPlan.Digest {
				t.Errorf("digests differ: tty=%s flag=%s", ttyPlan.Digest, flagPlan.Digest)
			}
			if len(ttyPlan.Steps) != len(flagPlan.Steps) {
				t.Fatalf("step counts differ: tty=%d flag=%d", len(ttyPlan.Steps), len(flagPlan.Steps))
			}
			for i := range ttyPlan.Steps {
				if !reflect.DeepEqual(ttyPlan.Steps[i], flagPlan.Steps[i]) {
					t.Errorf("step %d differs:\n tty=%+v\nflag=%+v", i, ttyPlan.Steps[i], flagPlan.Steps[i])
				}
			}
		})
	}
}

func TestJourneyDegradesWithoutATTY(t *testing.T) {
	isolate(t)
	prev := haveTTY
	haveTTY = func() bool { return false }
	t.Cleanup(func() { haveTTY = prev })

	code, stdout, stderr := capture(t, "journey")
	if code != exitUsage {
		t.Errorf("exit = %d, want %d", code, exitUsage)
	}
	if stdout != "" {
		t.Errorf("wrote to stdout with no terminal: %q", stdout)
	}
	for _, want := range []string{
		"needs a terminal",
		"peer-setup plan --preset",
		"peer-setup apply --plan",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("the refusal does not name %q — an operator in CI is left with nothing to run:\n%s", want, stderr)
		}
	}
}

func TestJourneyRefusesPresetRatherThanIgnoringIt(t *testing.T) {
	isolate(t)
	code, _, stderr := capture(t, "journey", "--preset", "fleet")
	if code != exitUsage {
		t.Errorf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "peer-setup plan --preset fleet") {
		t.Errorf("the refusal does not name the verb that does want --preset:\n%s", stderr)
	}
}

func TestJourneyIsInUsage(t *testing.T) {
	isolate(t)
	_, stdout, _ := capture(t, "help")
	for _, want := range []string{"journey", "uninstall"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("usage does not mention the %q verb:\n%s", want, stdout)
		}
	}
}

func TestJourneyOnWindowsAsksTheConsole(t *testing.T) {
	prev := windowsCanAsk
	t.Cleanup(func() { windowsCanAsk = prev })
	for _, console := range []bool{true, false} {
		windowsCanAsk = func() bool { return console }
		if canPrompt("windows") != console {
			t.Errorf("console %t was not used", console)
		}
	}
}
