//go:build windows

package main

import (
	"io"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func detachAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windowsDetachFlags(jobAllowsBreakaway())}
}

func prepareDoctorConsole(io.Writer) {}

// jobAllowsBreakaway reports whether this process sits in a job object that
// permits CREATE_BREAKAWAY_FROM_JOB. Asking for breakaway from a job that
// forbids it makes CreateProcess fail with ERROR_ACCESS_DENIED, so the flag
// is only set when the job says yes. Not in a job (the query fails) means
// there is nothing to break away from; silent breakaway means children
// already leave the job on their own. Either way the flag is unnecessary.
func jobAllowsBreakaway() bool {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	if err != nil {
		return false
	}
	return info.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0
}
