//go:build darwin

package copilot

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestASecondCopilotHireReusesTheSavedCheck(t *testing.T) {
	l := newJobLab(t)
	l.d.LimitReads()
	l.turn(1, nil, commandCall("echo one"))
	dir := (&jobFence{d: l.d}).results()
	saved := func() (string, string) {
		t.Helper()
		found, _ := filepath.Glob(filepath.Join(dir, "*.json"))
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
	for _, policy := range policyPaths() {
		if !strings.Contains(text, policy) {
			t.Errorf("a changed %s would not make peer check again", policy)
		}
	}
	at := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	older := regexp.MustCompile(`("checked_at": ")[^"]*`).ReplaceAllString(text, "${1}"+at)
	l.put(path, older)
	l.model.Script(commandCall("echo two"))
	env, err := l.d.Invoke(context.Background(), &driver.Engagement{EngagementID: "second", Turn: 1, ModelRequested: jobCheckModel, Workdir: &l.work}, "go")
	if err != nil || env.Error != nil || len(l.model.Outputs()) != 1 {
		t.Fatalf("second hire: %v %+v", err, env.Error)
	}
	if _, got := saved(); got != older || got == text {
		t.Errorf("the second hire ran the whole check again: %s", got)
	}
}

func TestAMadeUpCopilotVersionRunsOnceItsCheckPasses(t *testing.T) {
	l := newJobLab(t)
	limits := func(version string) fence.Profile {
		l.d.cfg.VersionProbe = func() string { return version }
		granted, err := l.d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		return granted
	}
	tested, got := limits(copilotVersionMeasured), limits("99.0.0")
	for name, claim := range tested {
		if got[name].Enforcement != claim.Enforcement {
			t.Errorf("%s is %s on a made-up version, %s on the tested one", name, got[name].Enforcement, claim.Enforcement)
		}
	}
	if got[fence.SlatFS].Enforcement != fence.Enforced {
		t.Errorf("limits: %+v", got)
	}
	env, _ := l.turn(1, nil, commandCall("echo made > made"))
	for _, w := range env.Warnings {
		if w.Code == envelope.WarningCodeSeatVersionUntested {
			t.Errorf("a checked version still warns: %s", w.Message)
		}
	}
	if _, err := os.Stat(filepath.Join(l.work, "made")); err != nil {
		t.Errorf("the job did no work: %v", err)
	}
	if saved, _ := filepath.Glob(filepath.Join((&jobFence{d: l.d}).results(), "*.json")); len(saved) != 1 {
		t.Errorf("%d saved checks", len(saved))
	}
}
