//go:build windows

package stateroot

import (
	"golang.org/x/sys/windows"
	"os"
)

func cwdWritable(cwd string) bool {
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return false
	}
	p, err := windows.UTF16PtrFromString(cwd)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p)
	return err == nil && attrs&windows.FILE_ATTRIBUTE_READONLY == 0
}
