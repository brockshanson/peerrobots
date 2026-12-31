//go:build !windows

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func featureLister(t *testing.T, list string) (program string, env []string) {
	t.Helper()
	program = filepath.Join(t.TempDir(), "codex")
	script := "#!/bin/sh\n[ \"$*\" = 'features list' ] && [ -z \"$OPENAI_API_KEY\" ] || exit 1\ncat <<'END'\n" + list + "END\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "OPENAI_API_KEY=made-up"}
}

func TestOnlySwitchesThatThisCodexListsAreTurnedOff(t *testing.T) {
	for list, want := range map[string][]string{
		"":                      nil,
		"goals  stable  true\n": nil,
		"token_budget  under development  true\n":                                                      {"--disable", "token_budget"},
		"token_budget  stable  false\ngoals  stable  true\nsend_message_to_user_async  stable  true\n": {"--disable", "send_message_to_user_async", "--disable", "token_budget"},
		"token_budget  removed  false\n":                                                               nil,
		"error: unrecognized subcommand\n":                                                             nil,
	} {
		program, env := featureLister(t, list)
		if got := toolsOff(t.Context(), program, env); !slices.Equal(got, want) {
			t.Errorf("Codex lists %q: %q, want %q", list, got, want)
		}
	}
	if got := toolsOff(t.Context(), filepath.Join(t.TempDir(), "missing"), nil); got != nil {
		t.Errorf("no Codex: %q", got)
	}
	for tool := range toolSwitches {
		if slices.Contains(knownTools, tool) {
			t.Errorf("%s is both allowed and turned off", tool)
		}
	}
}

func TestTheCheckAndTheJobTurnOffTheSameTools(t *testing.T) {
	program, env := featureLister(t, "token_budget  stable  true\n")
	off := []string{"--disable", "token_budget"}
	for _, platform := range []string{"darwin", "linux"} {
		var checked launchPlan
		d := splitDriver(t, platform, &fakeRunner{})
		d.limitSecrets = platform == "darwin"
		d.checkJob = func(_ context.Context, _ *Driver, plan launchPlan) error { checked = plan; return nil }
		d.startSplit = func(_ context.Context, _ *Driver, plan launchPlan) (launch, error) {
			checked = plan
			return launch{args: plan.args}, nil
		}
		if !d.split() && !d.checksJobs() {
			continue
		}
		run, err := d.prepareLaunch(t.Context(), launchPlan{program: program, env: env, args: []string{"exec", "--", "brief"}})
		if err != nil {
			t.Fatal(err)
		}
		if want := append(slices.Clone(off), "exec", "--", "brief"); !slices.Equal(run.args, want) || !slices.Equal(checked.off, off) {
			t.Errorf("%s: the job runs %q and the check turns off %q", platform, run.args, checked.off)
		}
	}
}

func TestAPassCountsOnlyForTheSameSwitches(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	with := launchPlan{program: file, source: file, sha: "a", off: []string{"--disable", "token_budget"}}
	without := with
	without.off = nil

	d := splitDriver(t, "linux", &fakeRunner{})
	a, errA := d.jobKey(with)
	b, errB := d.jobKey(without)
	if errA != nil || errB != nil || a.Launch == "" || a.Launch == b.Launch {
		t.Errorf("Linux: a pass without the switch counts for a job with it: %v %v", errA, errB)
	}
	s := &splitRun{d: splitDriver(t, "darwin", &fakeRunner{}), root: filepath.Dir(file), dir: t.TempDir(), profile: file, wrap: []string{"-f", file}}
	s.main.Program, s.main.Helper = file, file
	if a, b := s.key(with), s.key(without); a.Launch == "" || a.Launch == b.Launch {
		t.Error("macOS: a pass without the switch counts for a job with it")
	}
}

func TestACheckOnMacOSIsNotKeptForOtherCompanySettings(t *testing.T) {
	file, settings := filepath.Join(t.TempDir(), "file"), t.TempDir()
	company := filepath.Join(settings, "requirements.toml")
	if err := errors.Join(os.WriteFile(file, nil, 0o600), os.WriteFile(company, []byte("a = 1\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	s := &splitRun{d: splitDriver(t, "darwin", &fakeRunner{}), root: filepath.Dir(file), dir: t.TempDir(), profile: file, wrap: []string{"-f", file}}
	s.main.Program, s.main.Helper, s.d.settings = file, file, settings
	plan, done := launchPlan{program: file, source: file, sha: "a"}, selfcheck.Report{Note: "done"}
	key := s.key(plan)
	if got := s.ifUnchanged(key, plan, done); got.Stopped != nil || got.Note != "done" {
		t.Errorf("nothing changed: %+v", got)
	}
	if err := os.WriteFile(company, []byte("a = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.ifUnchanged(key, plan, done); got.Stopped == nil {
		t.Error("the settings changed during the check, and its result was kept")
	}
}

func TestAnUnknownToolSaysWhatToDo(t *testing.T) {
	runs := 0
	err := selfcheck.Check(t.Context(), func(context.Context) selfcheck.Report {
		runs++
		return launchPlan{}.advise(selfcheck.Report{Stopped: errUnknownTool, Settled: true})
	}, selfcheck.Files)
	if err == nil || !strings.HasSuffix(err.Error(), ". Choose another model with --model, update peer, or use another agent") || strings.Contains(err.Error(), "Run it again") || runs != 1 {
		t.Errorf("%d runs, %v", runs, err)
	}
}
