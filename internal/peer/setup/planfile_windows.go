//go:build windows

package setup

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openPlanFile(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	if err := checkPlanFile(path, h); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func checkPlanFile(path string, h windows.Handle) error {
	if kind, err := windows.GetFileType(h); err != nil || kind != windows.FILE_TYPE_DISK {
		return unsafePlan(path, "is not a regular file")
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return unsafePlan(path, "is a link")
	}
	if info.NumberOfLinks == 0 {
		return errPlanReplaced
	}
	if info.NumberOfLinks != 1 {
		return unsafePlan(path, "is a hard link")
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return checkPlanSecurity(path, sd)
}

func checkPlanSecurity(path string, sd *windows.SECURITY_DESCRIPTOR) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	// An elevated prompt creates files owned by Administrators, not the user.
	trusted := func(sid *windows.SID) bool {
		return sid.Equals(user.User.Sid) ||
			sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
			sid.IsWellKnown(windows.WinLocalSystemSid) ||
			sid.IsWellKnown(windows.WinCreatorOwnerRightsSid)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !trusted(owner) {
		return unsafePlan(path, "belongs to another user")
	}
	const canChange = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.WRITE_DAC |
		windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return unsafePlan(path, "can be changed by other users")
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			(ace.Mask&canChange != 0 && !trusted((*windows.SID)(unsafe.Pointer(&ace.SidStart)))) {
			return unsafePlan(path, "can be changed by other users")
		}
	}
	return nil
}
