//go:build windows

package gemini

import (
	"os"
	"syscall"
)

// statIdentity reads the volume serial and file index from
// GetFileInformationByHandle, the windows analogue of dev+inode, alongside
// size and mtime. os.SameFile is not usable here: on windows it loads the
// file index lazily from the path at comparison time, so after a
// rename-over it would read the NEW file's index and report "same".
func statIdentity(p string) (fileIdentity, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return fileIdentity{}, err
	}
	id := fileIdentity{Size: fi.Size(), ModTime: fi.ModTime().UnixNano()}
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return fileIdentity{}, err
	}
	h, err := syscall.CreateFile(name, 0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fileIdentity{}, err
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return fileIdentity{}, err
	}
	id.Dev = uint64(info.VolumeSerialNumber)
	id.Ino = uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	return id, nil
}
