//go:build windows

package fsutil

import (
	"os"

	"golang.org/x/sys/windows"
)

// OpenShared opens path read-only for a long-lived reader, adding
// FILE_SHARE_DELETE to the read/write sharing os.Open grants, so a writer
// can still rename over or delete the file while it is held open
// Without it, a tailer holding events.jsonl makes every
// RenameReplace onto that path fail until the tailer lets go.
func OpenShared(path string) (*os.File, error) {
	return OpenReplaced(func() (*os.File, error) { return openShared(path) })
}

func openShared(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(fixLongPath(path))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if err == windows.ERROR_FILE_NOT_FOUND || err == windows.ERROR_PATH_NOT_FOUND {
			err = os.ErrNotExist
		}
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
