//go:build unix

package main

import (
	"io"
	"syscall"
)

func detachAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func prepareDoctorConsole(io.Writer) {}
