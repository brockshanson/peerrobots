package setup

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/savedvars"
)

func TestPlanAndUninstallListTheSavedVariables(t *testing.T) {
	env := testEnv(t, t.TempDir(), nil, nil)
	saved := savedvars.NewFake(savedvars.Value{Name: "KEY", Text: "k1"})
	env.Saved = saved.Registry()
	isMoved := func() bool { return len(saved.Saved()) == 0 }

	if steps := savedVarsSteps(env, Detection{Hosts: []HostDetection{{ID: "claude", State: StatePresent}}}); steps != nil {
		t.Errorf("no seat needs it: %+v", steps)
	}
	hosts := Detection{Hosts: []HostDetection{{ID: "agy", State: StatePresent}}}
	steps := savedVarsSteps(env, hosts)
	if len(steps) != 1 || !steps[0].Manual || !strings.Contains(steps[0].Summary, "run peer-setup windows;") || !slices.Equal(steps[0].Targets, []string{"KEY"}) {
		t.Fatalf("plan: %+v", steps)
	}

	if err := env.Saved.Move("peer-setup"); err != nil {
		t.Fatal(err)
	}
	if steps := savedVarsSteps(env, hosts); steps != nil {
		t.Errorf("already done: %+v", steps)
	}

	dir, prior := installedBridge(t, env, "claude", map[string]string{"plugin.json": "{}"})
	first, err := DefaultReceiptPath(env)
	if err != nil {
		t.Fatal(err)
	}
	mine, second := filepath.Join(filepath.Dir(first), "claude-receipt.json"), filepath.Join(filepath.Dir(first), "codex-receipt.json")
	if err := WriteReceipt(mine, prior); err != nil {
		t.Fatal(err)
	}
	listed := func(apply bool) Entry {
		t.Helper()
		out, err := Uninstall(env, prior, UninstallOptions{Apply: apply, Receipt: mine})
		if err != nil && !errors.Is(err, ErrUninstallRefused) {
			t.Fatal(err)
		}
		for _, e := range out.Entries {
			if e.StepID == savedVarsStep {
				return e
			}
		}
		return Entry{}
	}
	kept := func(why string, apply bool) {
		t.Helper()
		if got := listed(apply); !isMoved() || got.Outcome != OutcomeUnchanged || !strings.Contains(got.Provenance.Detail, why) || !strings.Contains(got.Provenance.Detail, savedvars.Undo) {
			t.Errorf("want it kept for %s: %+v", why, got)
		}
	}
	if got := listed(false); got.Outcome != OutcomeUnchanged || !strings.Contains(got.Provenance.Detail, "PREVIEW") || !isMoved() {
		t.Errorf("preview: %+v", got)
	}

	added := filepath.Join(dir, "mine.txt")
	if err := os.WriteFile(added, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	kept("not all removed", true)
	if err := os.Remove(added); err != nil {
		t.Fatal(err)
	}

	if err := WriteReceipt(second, prior); err != nil {
		t.Fatal(err)
	}
	kept(second, false)
	kept(second, true)
	if err := os.WriteFile(second, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept(second, true)
	done := prior
	done.Verb = "uninstall"
	if err := done.Freeze(); err != nil {
		t.Fatal(err)
	}
	if err := WriteReceipt(second, done); err != nil {
		t.Fatal(err)
	}

	other, err := bridgeInstallDir(env, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	kept(other, true)
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}

	if got := listed(true); got.Outcome != OutcomeApplied || isMoved() {
		t.Errorf("last uninstall: %+v", got)
	}
	if got := listed(true); got.StepID != "" {
		t.Errorf("second uninstall: %+v", got)
	}
}
