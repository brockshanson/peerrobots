// delegation_test.go pins FindByDelegationID: the scan a CLI dlg_
// resolver relies on to find every engagement sharing a
// delegation, must skip lock/temp files the same way the directory holds
// them and never surface a row it cannot load.
package registry

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindByDelegationID_ReturnsOnlyMatchingRowsSorted(t *testing.T) {
	root := mustRoot(t)
	dlg := "dlg_01jq4z8k7m3fa9x2vb6ncwefaa"
	other := "dlg_01jq4z8k7m3fa9x2vb6ncwefbb"

	rowB := minimalRow("eng_01jq4z8k7m3fa9x2vb6ncwefcc", StateIdle, nil)
	rowB.DelegationID = dlg
	rowA := minimalRow("eng_01jq4z8k7m3fa9x2vb6ncwefdd", StateIdle, nil)
	rowA.DelegationID = dlg
	rowOther := minimalRow("eng_01jq4z8k7m3fa9x2vb6ncwefee", StateIdle, nil)
	rowOther.DelegationID = other

	for _, r := range []*Row{rowB, rowA, rowOther} {
		if err := Create(root, r); err != nil {
			t.Fatalf("Create %s: %v", r.EngagementID, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "eng_01jq4z8k7m3fa9x2vb6ncwefcc.lock"), []byte("1.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "eng_01jq4z8k7m3fa9x2vb6ncwefff.json.tmp.1.1"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := FindByDelegationID(root, dlg)
	if err != nil {
		t.Fatalf("FindByDelegationID: %v", err)
	}
	want := []string{"eng_01jq4z8k7m3fa9x2vb6ncwefcc", "eng_01jq4z8k7m3fa9x2vb6ncwefdd"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("FindByDelegationID = %v, want %v sorted", got, want)
	}
}

func TestFindByDelegationID_NoMatchesIsEmptyNotError(t *testing.T) {
	root := mustRoot(t)
	row := minimalRow("eng_01jq4z8k7m3fa9x2vb6ncwefgg", StateIdle, nil)
	row.DelegationID = "dlg_01jq4z8k7m3fa9x2vb6ncwefhh"
	if err := Create(root, row); err != nil {
		t.Fatal(err)
	}
	got, err := FindByDelegationID(root, "dlg_01jq4z8k7m3fa9x2vb6ncwefii")
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v, want no matches and no error", got, err)
	}
}

func TestFindByDelegationID_MissingRootIsEmptyNotError(t *testing.T) {
	got, err := FindByDelegationID(filepath.Join(t.TempDir(), "does-not-exist"), "dlg_01jq4z8k7m3fa9x2vb6ncwefjj")
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v, want a missing registry root to read as empty", got, err)
	}
}
