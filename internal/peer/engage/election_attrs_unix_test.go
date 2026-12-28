//go:build unix

package engage

import "syscall"

func electionChildAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
