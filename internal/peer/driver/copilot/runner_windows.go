//go:build windows

package copilot

import "os/exec"

func setSession(*exec.Cmd) {}
