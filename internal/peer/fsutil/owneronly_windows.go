//go:build windows

package fsutil

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// RestrictFileToCurrentUser replaces inherited access with one full-control
// ACE for the current user. It uses the Windows security API directly rather
// than icacls, so callers never depend on cmd.exe, PATH, or localized output
// while protecting a private file.
func RestrictFileToCurrentUser(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("get current user SID: %w", err)
	}
	// Set a file-specific full-control mask rather than GENERIC_ALL. Windows
	// expands generic rights while creating the DACL, so this is also the mask
	// a subsequent DACL read-back observes (0x1f01ff).
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.STANDARD_RIGHTS_ALL | 0x1ff,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, nil)
	if err != nil {
		return fmt.Errorf("make current-user ACL: %w", err)
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		acl,
		nil,
	)
}
