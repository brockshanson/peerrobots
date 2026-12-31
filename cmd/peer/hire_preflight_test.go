package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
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
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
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
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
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
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
	assertRefusedBeforeAdmission(t, code, out, "hire_worktree_root_unavailable", *spawned, ledger)
}

func TestPlannedHireCapableRepositoryIsListed(t *testing.T) {
	plannedHireFixture(t, nil)
	if !plannedHireAvailable(os.Getenv) {
		t.Fatal("a capable repository is not listed")
	}
}

func TestPlannedHireSaysThatItsCheckRanOutOfTime(t *testing.T) {
	spawned, ledger := plannedHireFixtureLedger(t, nil)
	old := plannedHireCheckLimit
	t.Cleanup(func() { plannedHireCheckLimit = old })
	plannedHireCheckLimit = time.Nanosecond
	if !plannedHireAvailable(os.Getenv) {
		t.Error("a slow check reads as a server that can't hire")
	}
	if _, err := readyPlannedHire(t.Context(), &plannedHireAuthority{BaseRef: "HEAD", Executable: os.Args[0], Config: hireauth.Config{RepositoryRoot: t.TempDir()}}); err == nil || err.Error() != plannedHireTimedOut {
		t.Errorf("a slow second check: %v", err)
	}
	code, out := runPlannedHireJSON(t, "--planned", "--json", "--model", "gpt-6.1-terra", "codex", "--", "do the thing")
	assertRefusedBeforeAdmission(t, code, out, plannedHireTimedOut, *spawned, ledger)
	if !strings.Contains(out.Warnings[0], "ran out of time") {
		t.Errorf("the refusal gives another reason: %q", out.Warnings)
	}
	plannedHireCheckLimit = old
	if _, err := readyPlannedHire(t.Context(), &plannedHireAuthority{TimedOut: true}); err == nil || err.Error() != plannedHireTimedOut {
		t.Errorf("a slow search for the repository: %v", err)
	}
	plannedHireCheckLimit = time.Nanosecond
	t.Setenv("PEER_MCP_HIRE_BASE", "")
	if plannedHireAvailable(os.Getenv) {
		t.Error("a server without a base can hire")
	}
}
