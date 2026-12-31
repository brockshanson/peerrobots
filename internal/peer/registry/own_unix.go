//go:build !windows

package registry

import "syscall"

const readOnly = syscall.EROFS
