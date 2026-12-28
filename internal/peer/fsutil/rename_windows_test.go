package fsutil

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestRenameReplace_WaitsForAFileHeldForAWhile(t *testing.T) {
	dir := t.TempDir()
	target, tmp := filepath.Join(dir, "row.json"), filepath.Join(dir, "row.json.tmp")
	for path, text := range map[string]string{target: "old", tmp: "new"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := renameOnce(tmp, target); !transientLock(err) {
		t.Errorf("a held file: %v, want a passing lock error", err)
	}
	time.AfterFunc(3*time.Second, func() { _ = windows.CloseHandle(h) })
	if err := RenameReplace(tmp, target); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new" {
		t.Errorf("%q %v", got, err)
	}
}
