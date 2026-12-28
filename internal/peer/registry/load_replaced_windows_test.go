//go:build windows

package registry

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestLoadReadsARowThatIsBeingReplaced(t *testing.T) {
	root := mustRoot(t)
	row := minimalRow("eng_replaced", StateIdle, nil)
	if err := Create(root, row); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(rowPath(root, row.EngagementID))
	if err != nil {
		t.Fatal(err)
	}
	replacing, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(replacing)
	if _, err := Load(root, row.EngagementID); err != nil {
		t.Error(err)
	}
}
