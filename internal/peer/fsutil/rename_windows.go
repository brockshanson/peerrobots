//go:build windows

package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	renameAttempts   = 55
	renameBackoff    = 5 * time.Millisecond
	renameBackoffCap = 200 * time.Millisecond
)

// FileRenameInfoEx and its flags (winbase.h / ntifs.h). x/sys/windows has
// the information class enum but not these flag values.
const (
	fileRenameInfoEx                  = 22
	fileRenameFlagReplaceIfExists     = 0x1
	fileRenameFlagPOSIXSemantics      = 0x2
	fileRenameFlagIgnoreReadonlyAttrs = 0x40
)

// fileRenameInfo mirrors FILE_RENAME_INFO with the Flags arm of its union.
// FileName is variable-length; the struct only fixes the header layout.
type fileRenameInfo struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// RenameReplace atomically replaces newpath with oldpath.
//
// A plain MoveFileEx replace fails with ERROR_ACCESS_DENIED whenever any
// handle is open on the target, even one opened with FILE_SHARE_DELETE, so a
// tailer holding events.jsonl or a reader mid-Load blocks every writer. The
// POSIX-semantics rename (FileRenameInfoEx, Windows 10 1809+, NTFS) behaves
// like rename(2) instead: the old target is unlinked while open handles keep
// reading it, provided they were opened with FILE_SHARE_DELETE (OpenShared).
// Where that rename is unsupported (older Windows, FAT, some network
// filesystems) it falls back to MoveFileEx.
//
// ERROR_ACCESS_DENIED, ERROR_SHARING_VIOLATION and ERROR_LOCK_VIOLATION
// still happen transiently (a concurrent writer mid-replace, Defender
// scanning a file it has just seen created, a reader without
// FILE_SHARE_DELETE), so they are retried for about 10 s. Any other
// error returns at once.
func RenameReplace(oldpath, newpath string) error {
	delay := renameBackoff
	for attempt := 1; ; attempt++ {
		err := renameOnce(oldpath, newpath)
		if err == nil {
			return nil
		}
		if attempt == renameAttempts || !transientLock(err) {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
		}
		time.Sleep(delay)
		if delay *= 2; delay > renameBackoffCap {
			delay = renameBackoffCap
		}
	}
}

func RenameReplaceOnce(oldpath, newpath string) error { return renameOnce(oldpath, newpath) }

func renameOnce(oldpath, newpath string) error {
	err := renamePOSIX(oldpath, newpath)
	if err == nil || !posixRenameUnsupported(err) {
		return err
	}
	from, err := windows.UTF16PtrFromString(fixLongPath(oldpath))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(fixLongPath(newpath))
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func renamePOSIX(oldpath, newpath string) error {
	src, err := windows.UTF16PtrFromString(fixLongPath(oldpath))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(src, windows.DELETE|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	abs, err := filepath.Abs(newpath)
	if err != nil {
		return err
	}
	name, err := windows.UTF16FromString(fixLongPath(abs))
	if err != nil {
		return err
	}
	name = name[:len(name)-1] // FileNameLength excludes the terminator

	headerSize := unsafe.Offsetof(fileRenameInfo{}.FileName)
	size := headerSize + uintptr(len(name)+1)*2
	buf := make([]uint64, (size+7)/8) // uint64 backing keeps the header aligned
	info := (*fileRenameInfo)(unsafe.Pointer(&buf[0]))
	info.Flags = fileRenameFlagReplaceIfExists | fileRenameFlagPOSIXSemantics | fileRenameFlagIgnoreReadonlyAttrs
	info.FileNameLength = uint32(len(name) * 2)
	copy(unsafe.Slice(&info.FileName[0], len(name)+1), name)

	return windows.SetFileInformationByHandle(h, fileRenameInfoEx, (*byte)(unsafe.Pointer(info)), uint32(size))
}

func posixRenameUnsupported(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_PARAMETER) ||
		errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}

func transientLock(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
