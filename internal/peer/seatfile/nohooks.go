package seatfile

import (
	"os"
	"runtime"
)

// NoHooks is the git setting that keeps a repository's hooks from running. On
// Windows a bare NUL would not: git looks for a folder of that name, which a
// seat can create in its worktree (measured, git 2.51.0).
var NoHooks = noHooks(runtime.GOOS)

func noHooks(goos string) string {
	if goos == "windows" {
		return `core.hooksPath=\\.\NUL`
	}
	return "core.hooksPath=" + os.DevNull
}
