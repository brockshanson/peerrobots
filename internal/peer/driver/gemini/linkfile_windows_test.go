//go:build windows

package gemini

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestLinkOrCopy_CopyHasCurrentUserOnlyDACL(t *testing.T) {
	withLinkSeams(t, refuse, refuse)
	dir := t.TempDir()
	src := filepath.Join(dir, "token")
	if err := os.WriteFile(src, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "copied-token")
	method, err := linkOrCopy(src, dst)
	if err != nil || method != linkCopy {
		t.Fatalf("linkOrCopy = %q, %v; want private copy", method, err)
	}
	assertCurrentUserOnlyDACL(t, dst)
}

func assertCurrentUserOnlyDACL(t *testing.T, path string) {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read copied-file DACL: %v", err)
	}
	control, _, err := descriptor.Control()
	if err != nil {
		t.Fatalf("read copied-file DACL control: %v", err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("copied-file DACL is inheritable, want protected")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatalf("read copied-file DACL: %v", err)
	}
	if dacl == nil {
		t.Fatal("copied-file DACL is empty, want exactly current-user ACE")
	}
	if dacl.AceCount != 1 {
		t.Fatalf("copied-file DACL entries = %d, want exactly current-user ACE", dacl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatalf("read copied-file DACL entry: %v", err)
	}
	const fileFullControl = windows.STANDARD_RIGHTS_ALL | 0x1ff
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Mask != fileFullControl {
		t.Fatalf("copied-file ACE = type %d mask %#x, want allow full control", ace.Header.AceType, ace.Mask)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("get current user SID: %v", err)
	}
	aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !user.User.Sid.Equals(aceSID) {
		t.Fatalf("copied-file ACE SID = %s, want current user %s", aceSID, user.User.Sid)
	}
}
