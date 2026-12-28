//go:build windows

package gemini

import "os/exec"

func setSpawnAttrs(*exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }
