package selfcheck

import (
	"os"

	"golang.org/x/sys/unix"
)

func networkID() string { return "" }

func environmentOf(pid int) ([]byte, error) { return unix.SysctlRaw("kern.procargs2", pid) }

func ownProcess() error {
	_, err := unix.SysctlKinfoProc("kern.proc.pid", os.Getpid())
	return err
}
