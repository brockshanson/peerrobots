//go:build darwin || linux

package selfcheck

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"

	"golang.org/x/sys/unix"
)

var (
	netRefusals = []error{syscall.ENETUNREACH}
	noListener  = error(syscall.ECONNREFUSED)
	noAnswer    = error(syscall.ETIMEDOUT)
)

func ownSocket() error {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return err
	}
	_, err = unix.Write(pair[0], []byte{1})
	if err == nil {
		_, err = unix.Read(pair[1], make([]byte, 1))
	}
	return errors.Join(err, unix.Close(pair[0]), unix.Close(pair[1]))
}

func identity(info fs.FileInfo) (string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("the system does not say which file this is")
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino), nil
}

func Desktop() bool { return true }
