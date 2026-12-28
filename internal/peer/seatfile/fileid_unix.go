//go:build !windows

package seatfile

import (
	"errors"
	"os"
	"syscall"
)

func identify(path string) (FileID, uint64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return FileID{}, 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileID{}, 0, errors.New("file identity unavailable")
	}
	return FileID{volume: uint64(st.Dev), file: uint64(st.Ino)}, uint64(st.Nlink), nil
}
