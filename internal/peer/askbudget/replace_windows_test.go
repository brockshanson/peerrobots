//go:build windows

package askbudget

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestTheBudgetIsReplacedWhileAnotherAskReadsIt(t *testing.T) {
	root := t.TempDir()
	path, next := filepath.Join(root, stateName), filepath.Join(root, "next")
	for p, text := range map[string]string{path: "old", next: "new"} {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	reader, err := r.Open(stateName)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	from, _ := windows.UTF16PtrFromString(next)
	to, _ := windows.UTF16PtrFromString(path)
	if windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING) == nil {
		t.Fatal("a plain replacement must fail here, or this test shows nothing")
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := replaceState(t.Context(), dir, root, "next"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "new" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestABudgetThatAnotherProgramHoldsIsNotReplacedPastTheDeadline(t *testing.T) {
	root := t.TempDir()
	admit(t, service(100), root, "eng_one", policy(24))
	name, _ := windows.UTF16PtrFromString(filepath.Join(root, stateName))
	held, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(held)
	s := service(100)
	s.duration = 300 * time.Millisecond
	_, err = s.Admit(t.Context(), root, req("eng_two"), policy(24))
	requireCode(t, err, "budget_deadline_exceeded")
	if err.(*Error).Uncertain {
		t.Fatal("an ask past its deadline may have been charged")
	}
}
