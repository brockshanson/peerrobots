//go:build windows

package setup

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// assertReceiptOwnerOnly reads the stored DACL back from NTFS rather than
// trusting the write call. It intentionally permits no inherited SYSTEM or
// Administrators ACE: the receipt is for the current user only.
func assertReceiptOwnerOnly(t *testing.T, path string) {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read receipt DACL: %v", err)
	}
	control, _, err := descriptor.Control()
	if err != nil {
		t.Fatalf("read receipt DACL control: %v", err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("receipt DACL is inheritable, want protected")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatalf("read receipt DACL: %v", err)
	}
	if dacl == nil {
		t.Fatal("receipt DACL is empty, want exactly current-user ACE")
	}
	if dacl.AceCount != 1 {
		t.Fatalf("receipt DACL entries = %d, want exactly current-user ACE", dacl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatalf("read receipt DACL entry: %v", err)
	}
	const fileFullControl = windows.STANDARD_RIGHTS_ALL | 0x1ff
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Mask != fileFullControl {
		t.Fatalf("receipt ACE = type %d mask %#x, want allow full control", ace.Header.AceType, ace.Mask)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("get current user SID: %v", err)
	}
	aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !user.User.Sid.Equals(aceSID) {
		t.Fatalf("receipt ACE SID = %s, want current user %s", aceSID, user.User.Sid)
	}
}
