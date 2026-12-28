//go:build windows

package seatfile

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// RealPath returns path with every link followed. filepath.EvalSymlinks fails
// on a junction, which any user can create here.
func RealPath(path string) (string, error) {
	fail := func(err error) (string, error) { return "", &os.PathError{Op: "resolve", Path: path, Err: err} }
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fail(err)
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fail(err)
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1<<15)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return fail(err)
	}
	if int(n) >= len(buf) {
		return fail(windows.ERROR_INSUFFICIENT_BUFFER)
	}
	real := windows.UTF16ToString(buf[:n])
	if share, ok := strings.CutPrefix(real, `\\?\UNC\`); ok {
		return `\\` + share, nil
	}
	return strings.TrimPrefix(real, `\\?\`), nil
}
