package main

import (
	"os"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/savedvars"
)

func TestWindowsChangesNothingWithoutAClearYes(t *testing.T) {
	oldSaved, oldIn, oldAsk := windowsSaved, windowsIn, windowsCanAsk
	t.Cleanup(func() { windowsSaved, windowsIn, windowsCanAsk = oldSaved, oldIn, oldAsk })
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()

	for _, tc := range []struct {
		name, answer string
		args         []string
		noTerminal   bool
		changes      bool
		wantExit     int
	}{
		{name: "dry run", args: []string{"--dry-run"}, answer: "y\n"},
		{name: "no terminal", noTerminal: true, answer: "y\n", wantExit: 1},
		{name: "enter alone", answer: "\n", wantExit: 1},
		{name: "end of input", wantExit: 1},
		{name: "unclear", answer: "yep\n", wantExit: 1},
		{name: "unknown flag", args: []string{"--yes"}, answer: "y\n", wantExit: exitUsage},
		{name: "yes", answer: "Y\n", changes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := savedvars.NewFake(savedvars.Value{Name: "KEY", Text: "k1"})
			windowsSaved = fake.Registry()
			moved := func() bool { return len(fake.Saved()) == 0 }
			windowsCanAsk = func() bool { return !tc.noTerminal }
			run := func(args ...string) int {
				windowsIn = strings.NewReader(tc.answer)
				return runWindows(args, null, null)
			}
			if got := run(tc.args...); got != tc.wantExit || moved() != tc.changes {
				t.Fatalf("exit %d, moved %v", got, moved())
			}
			windowsIn = strings.NewReader("y\n")
			windowsCanAsk = func() bool { return true }
			if got := runWindows(nil, null, null); got != exitOK || !moved() {
				t.Fatalf("move: exit %d", got)
			}
			windowsCanAsk = func() bool { return !tc.noTerminal }
			if got := run(append([]string{"--undo"}, tc.args...)...); got != tc.wantExit || moved() == tc.changes {
				t.Fatalf("undo: exit %d, moved %v", got, moved())
			}
		})
	}
}

func TestSignInRefillsWithoutAsking(t *testing.T) {
	oldSaved, oldAsk := windowsSaved, windowsCanAsk
	t.Cleanup(func() { windowsSaved, windowsCanAsk = oldSaved, oldAsk })
	windowsCanAsk = func() bool { return false }
	fake := savedvars.NewFake(savedvars.Value{Name: "KEY", Text: "k1"})
	windowsSaved = fake.Registry()
	if err := windowsSaved.Move("peer-setup"); err != nil {
		t.Fatal(err)
	}
	want := len(fake.Session())
	windowsSaved.Remove("Volatile Environment", "KEY")
	if got := runWindows([]string{"--sign-in"}, os.Stdout, os.Stderr); got != exitOK || len(fake.Session()) != want {
		t.Errorf("exit %d, session %v", got, fake.Session())
	}
}
