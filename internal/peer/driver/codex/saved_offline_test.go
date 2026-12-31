//go:build darwin

package codex

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/project"
)

func TestASecondCodexJobReusesTheSavedCheck(t *testing.T) {
	l := newSplitLab(t, true, false)
	l.run(commandCall("echo one"))
	dir := outerfence.ResultsDir(l.d.cfg.Getenv, l.home)
	saved := func() (string, string) {
		t.Helper()
		found, _ := savedChecks(dir)
		if len(found) != 1 {
			t.Fatalf("%d saved results", len(found))
		}
		raw, err := os.ReadFile(found[0])
		if err != nil {
			t.Fatal(err)
		}
		return found[0], string(raw)
	}
	path, text := saved()
	at := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	older := regexp.MustCompile(`("checked_at": ")[^"]*`).ReplaceAllString(text, "${1}"+at)
	l.put(path, older)
	l.run(commandCall("echo two"))
	if _, got := saved(); got != older || got == text {
		t.Errorf("the second job ran the whole check again: %s", got)
	}
}

func TestASecondCodexAskInTheProjectReusesTheSavedCheck(t *testing.T) {
	l := newSplitLab(t, false, false)
	top := l.work
	for _, name := range []string{"a", "b"} {
		l.work = filepath.Join(top, ".peerrobots", "scratch", name)
		if err := os.MkdirAll(l.work, 0o700); err != nil {
			t.Fatal(err)
		}
		place, err := project.Find(top, l.home)
		if err != nil {
			t.Fatal(err)
		}
		view, err := project.Look(*place, filepath.Join(top, ".peerrobots"))
		if err != nil {
			t.Fatal(err)
		}
		if l.project = &view; !l.d.ReadProject() {
			t.Fatal("ReadProject refused")
		}
		l.run(commandCall("echo " + name))
	}
	if found, _ := savedChecks(outerfence.ResultsDir(l.d.cfg.Getenv, l.home)); len(found) != 1 {
		t.Errorf("%d saved results after two asks, want 1", len(found))
	}
}

func TestAMadeUpCodexVersionRunsOnceItsCheckPasses(t *testing.T) {
	l := newSplitLab(t, true, false)
	limits := func(version string) fence.Profile {
		l.d.cfg.VersionProbe = func() string { return version }
		granted, err := l.d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		return granted
	}
	tested, got := limits("codex-cli "+codexVersionMeasured), limits("codex-cli 99.0.0")
	for name, claim := range tested {
		if got[name].Enforcement != claim.Enforcement {
			t.Errorf("%s is %s on a made-up version, %s on the tested one", name, got[name].Enforcement, claim.Enforcement)
		}
	}
	if got[fence.SlatFS].Enforcement != fence.Enforced {
		t.Errorf("limits: %+v", got)
	}
	l.model.Script(commandCall("echo made > made"))
	env, err := l.d.Invoke(t.Context(), &driver.Engagement{EngagementID: "split", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work}, "go")
	if err != nil || env.Error != nil {
		t.Fatalf("%v %+v", err, env.Error)
	}
	for _, w := range env.Warnings {
		if w.Code == envelope.WarningCodeSeatVersionUntested {
			t.Errorf("a checked version still warns: %s", w.Message)
		}
	}
	if _, err := os.Stat(filepath.Join(l.work, "made")); err != nil {
		t.Errorf("the job did no work: %v", err)
	}
	if saved, _ := savedChecks(outerfence.ResultsDir(l.d.cfg.Getenv, l.home)); len(saved) != 1 {
		t.Errorf("%d saved checks", len(saved))
	}
}

func savedChecks(dir string) (checks []string, _ error) {
	all, err := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, name := range all {
		if raw, err := os.ReadFile(name); err == nil && strings.Contains(string(raw), `"checked_at"`) {
			checks = append(checks, name)
		}
	}
	return checks, err
}
