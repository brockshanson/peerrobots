//go:build windows

package doctor

import "os/exec"

func detachFromTerminal(*exec.Cmd) {}
