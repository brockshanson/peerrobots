package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func assertRefusedBeforeAdmission(t *testing.T, code int, out plannedHireStart, wantCode string, spawned []string, ledger *plannedLedger) {
	t.Helper()
	if code != exitRefused || out.Outcome != "unavailable" || out.Failure == nil || out.Failure.Code != wantCode {
		t.Fatalf("exit %d object %+v failure %+v", code, out, out.Failure)
	}
	if out.Reservation != "not_reserved" || out.Admission != nil || out.HireAdmission != nil || out.EngagementID != nil || out.BeadID != nil {
		t.Fatalf("refusal admitted or charged: %+v", out)
	}
	if len(spawned) != 0 || ledger.creates != 0 || ledger.claims != 0 {
		t.Fatalf("refusal had effects: spawned=%v creates=%d claims=%d", spawned, ledger.creates, ledger.claims)
	}
	if entries, _ := os.ReadDir(filepath.Join(os.Getenv("PEERROBOTS_DIR"), "registry")); len(entries) != 0 {
		t.Fatalf("refusal wrote registry rows: %v", entries)
	}
}

func TestPlannedHireWithoutLedgerRefusesBeforeAdmission(t *testing.T) {
	spawned, ledger := plannedHireFixtureLedger(t, nil)
	ledger.probeErr = errors.New("ledger_unavailable")
	if plannedHireAvailable(os.Getenv) {
		t.Fatal("peer_hire would be listed in a repository with no ledger")
	}
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-5.6-terra", "codex", "--", "do the thing")
	assertRefusedBeforeAdmission(t, code, out, "hire_ledger_unavailable", *spawned, ledger)
	if out.Failure.Precondition != "configured_repository_has_beads_ledger" {
		t.Fatalf("precondition is a label, not the check: %+v", out.Failure)
	}
}

func TestPlannedHireBadBaseRefusesBeforeAdmission(t *testing.T) {
	spawned, ledger := plannedHireFixtureLedger(t, nil)
	t.Setenv("PEER_MCP_HIRE_BASE", "no-such-branch")
	if plannedHireAvailable(os.Getenv) {
		t.Fatal("peer_hire would be listed with an unresolvable base")
	}
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-5.6-terra", "codex", "--", "do the thing")
	assertRefusedBeforeAdmission(t, code, out, "hire_configuration_unavailable", *spawned, ledger)
}

func TestPlannedHireUnwritableWorktreeRootRefusesBeforeAdmission(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits are not enforced here")
	}
	spawned, ledger := plannedHireFixtureLedger(t, nil)
	state := os.Getenv("PEERROBOTS_DIR")
	if err := os.MkdirAll(state, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(state, 0o700) })
	if plannedHireAvailable(os.Getenv) {
		t.Fatal("peer_hire would be listed with an unwritable worktree root")
	}
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-5.6-terra", "codex", "--", "do the thing")
	assertRefusedBeforeAdmission(t, code, out, "hire_worktree_root_unavailable", *spawned, ledger)
}

func TestPlannedHireCapableRepositoryIsListed(t *testing.T) {
	plannedHireFixture(t, nil)
	if !plannedHireAvailable(os.Getenv) {
		t.Fatal("a capable repository is not listed")
	}
}
