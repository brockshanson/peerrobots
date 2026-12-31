//go:build !windows

package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

var planUID = os.Geteuid

func openPlanFile(path string) (*os.File, error) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &st); err != nil {
		return nil, err
	}
	if uid := int(st.Uid); uid != 0 && uid != planUID() {
		return nil, unsafePlan(path, "is in a folder that belongs to another user")
	}
	// Group write is Ubuntu's default, and can't forge a file this user owns.
	if st.Mode&unix.S_IWOTH != 0 && st.Mode&unix.S_ISVTX == 0 {
		return nil, unsafePlan(path, "is in a folder that any user can change")
	}

	fd, err := unix.Openat(int(dir.Fd()), filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, unsafePlan(path, "is a link")
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	if err := checkPlanFile(path, fd); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func checkPlanFile(path string, fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return unsafePlan(path, "is not a regular file")
	case int(st.Uid) != planUID():
		return unsafePlan(path, "belongs to another user")
	case st.Mode&(unix.S_IWGRP|unix.S_IWOTH) != 0:
		return unsafePlan(path, fmt.Sprintf("can be changed by other users (mode %04o)", st.Mode&0o777))
	case st.Nlink == 0:
		return errPlanReplaced
	case st.Nlink != 1:
		return unsafePlan(path, "is a hard link")
	}
	return nil
}
