package main

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestAgyNamesGeminiInEveryAskForm(t *testing.T) {
	for name, tc := range map[string]struct {
		args      []string
		want      []string
		synthesis string
	}{
		"list":         {[]string{"agy,codex", "which?"}, []string{"gemini", "codex"}, ""},
		"--seats":      {[]string{"--seats", "codex,agy", "which?"}, []string{"codex", "gemini"}, ""},
		"--voice":      {[]string{"--voice", "agy:Architect", "--voice", "agy@m1", "which?"}, []string{"gemini", "gemini"}, ""},
		"--synthesize": {[]string{"codex,claude", "which?", "--synthesize", "agy"}, []string{"codex", "claude"}, "gemini"},
	} {
		t.Run(name, func(t *testing.T) {
			_, out, errout, _ := briefHarness(t, false, "")
			panelFakeSeats(t, map[string]string{"codex": "reported", "gemini": "reported", "claude": "reported"}, nil, nil)
			if code := run(append(append([]string{"ask"}, tc.args...), "--json"), out, errout); code != exitOK {
				t.Fatalf("exit %d: %s", code, readTestFile(t, errout))
			}
			panel, err := decodeAskPanel([]byte(readTestFile(t, out)))
			if err != nil || len(panel.Voices) != len(tc.want) {
				t.Fatalf("panel %+v, %v", panel, err)
			}
			for i, v := range panel.Voices {
				if v.Seat != tc.want[i] {
					t.Errorf("voice %d is saved as %q, want %q", i, v.Seat, tc.want[i])
				}
			}
			if tc.synthesis != "" && (panel.Synthesis == nil || panel.Synthesis.Seat != tc.synthesis) {
				t.Errorf("synthesis = %+v, want %s", panel.Synthesis, tc.synthesis)
			}
		})
	}
}

func TestAgyAndGeminiAreOneSeat(t *testing.T) {
	if _, err := parseAskSeats("agy,gemini"); err == nil || !strings.Contains(err.Error(), "duplicate ask agent gemini") {
		t.Fatalf("agy,gemini: %v", err)
	}
	specs, err := parseVoiceSpecs([]string{"agy:@critic@m1"})
	if err != nil || specs[0].Seat != "gemini" || specs[0].Persona != "@critic" || specs[0].Model != "m1" {
		t.Fatalf("agy with a role: %+v, %v", specs, err)
	}
	p, err := parseSeatArgs([]string{"add", "agy"})
	if err != nil || p.seat != "gemini" {
		t.Fatalf("peer seat add agy: %+v, %v", p, err)
	}
}

func TestAgyNamesGeminiForAHire(t *testing.T) {
	oldHire := resolveHireLauncher
	t.Cleanup(func() { resolveHireLauncher = oldHire })
	var got string
	resolveHireLauncher = func(seat, _, _ string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		got = seat
		return nil, "", "", errors.New("stop here")
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	runHire([]string{"agy", "do it"}, out, errout)
	if got != "gemini" {
		t.Fatalf("peer hire agy resolved %q", got)
	}
}

func TestAgyNamesGeminiForAPlannedHire(t *testing.T) {
	plannedHireFixture(t, nil)
	var got string
	resolvePlannedHireLauncher = func(seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		got = seat
		return resolveHireDetachTestLauncher(seat, model, effort, getenv, stderr)
	}
	runPlannedHireJSON(t, "--planned", "--json", "agy", "--", "do it")
	if got != "gemini" {
		t.Fatalf("a planned hire of agy resolved %q", got)
	}
}
