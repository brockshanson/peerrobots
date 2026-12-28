//go:build !linux

package procwall

import "os/exec"

func check() error { return nil }

// Start starts cmd. Only Linux needs the wall.
func Start(cmd *exec.Cmd) error { return cmd.Start() }
