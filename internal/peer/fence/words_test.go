package fence

import (
	"strings"
	"testing"
)

func TestLimitsLineReportsWritesAndReadsApart(t *testing.T) {
	p := Profile{
		SlatFS:       {Mode: "worktree", Enforcement: Enforced},
		SlatLedger:   {Mode: "write", Enforcement: Brokered},
		SlatNet:      {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnset},
		SlatServices: {Mode: "deny", Enforcement: Enforced},
		SlatSecrets:  {Mode: "deny", Enforcement: Enforced},
	}
	want := "writes: its own folder · reads: not limited · ledger: only through peer · net: not enforced · services: blocked · secrets: withheld"
	for limit, word := range map[string]string{"": "not limited", "project": "your project", "worktree": "its own folder"} {
		want := strings.Replace(want, "not limited", word, 1)
		if got := LimitsLine(p, limit); got != want {
			t.Errorf("LimitsLine = %q, want %q", got, want)
		}
	}
}

func TestLimitWordsNeverPrintsAnUnenforcedModeAsHeld(t *testing.T) {
	for _, slat := range AllSlats {
		for mode := range rank[slat] {
			if got := LimitWords(slat, SlatProfile{Mode: mode, Enforcement: Honor}); got != "not enforced" {
				t.Errorf("%s %s unenforced prints %q", slat, mode, got)
			}
			if got := LimitWords(slat, SlatProfile{Mode: mode, Enforcement: Enforced}); got == "" || got == "not enforced" {
				t.Errorf("%s %s enforced prints %q", slat, mode, got)
			}
			if _, ok := modeWords[slat][mode]; !ok {
				t.Errorf("%s mode %q has no words of its own", slat, mode)
			}
		}
	}
	if got := LimitWords(SlatNet, DegenerateProfile()[SlatNet]); got != "unknown" {
		t.Errorf("a run that never happened prints %q, want unknown", got)
	}
}

func TestReadsSummaryIsFitToPrint(t *testing.T) {
	for _, limit := range []string{"", "project", "worktree"} {
		_, summary := ReadWords(limit)
		if err := CheckUserText(summary, MaxSummaryLen); err != nil {
			t.Error(err)
		}
		if !strings.Contains(summary, "goes to its provider") {
			t.Errorf("reads summary drops the transmission disclosure: %q", summary)
		}
	}
}
