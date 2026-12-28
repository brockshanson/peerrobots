package winshim

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
)

// CommandContext is exec.CommandContext for a seat CLI. On windows it runs
// an npm .cmd shim as node + script (Resolve), so no prompt in args ever
// passes through cmd.exe, and a batch file it cannot read fails at Start
// with ErrUnreadableShim instead of running. Elsewhere it is exactly
// exec.CommandContext.
func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	if runtime.GOOS != "windows" {
		return exec.CommandContext(ctx, name, args...)
	}
	r, err := Resolve(name)
	if err != nil {
		cmd := exec.CommandContext(ctx, name, args...)
		if errors.Is(err, ErrUnreadableShim) {
			cmd.Err = err
		}
		return cmd
	}
	return exec.CommandContext(ctx, r.Path, append(append([]string{}, r.Args...), args...)...)
}
