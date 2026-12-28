//go:build unix

package supervisor

import (
	"syscall"
)

// DefaultPidProbe reports whether pid appears to be alive by sending signal
// 0 (POSIX: existence/permission check, no actual signal delivered) via a
// RAW syscall.Kill, not os.FindProcess/os.Process.Signal.
//
// This is a deliberate, measured choice, not a style preference. os.Process
// caches liveness state per-Process-struct and — as of the automatic
// zombie-reaping added in Go 1.23 — that cache is consulted even for a
// FRESH os.FindProcess(pid) call when the Go RUNTIME has already reaped pid
// via an unrelated exec.Cmd.Wait() elsewhere in the same binary: Signal
// then returns the stable sentinel os.ErrProcessDone ("os: process already
// finished") instead of attempting the syscall at all. Measured directly
// (see supervisor_test.go's kill-9 test, which failed under the
// os.Process-based probe until this fix): a process this same test binary
// spawned via exec.Cmd and reaped via cmd.Wait() reads back as "alive" from
// a brand-new os.FindProcess(pid) call, which is exactly backwards for a
// liveness probe. Bypassing os.Process entirely removes the dependency on
// that runtime-internal cache; syscall.Kill(pid, 0) always asks the kernel.
//
// This is the production PidProbe injected by Start when the caller
// supplies none.
//
// pid-reuse is not guarded against. See evaluator.go's PidProbe doc
// comment for why that is tolerable — the evaluator's ladder is structured
// so a false "alive" can only ever move a verdict toward caution (suspect,
// never abandoned).
func DefaultPidProbe(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, syscall.Signal(0))
	if err == nil {
		return true
	}
	// ESRCH: no such process — genuinely dead. EPERM: a process exists but
	// we lack permission to signal it — still alive, from this evaluator's
	// point of view, so it is NOT treated as dead. Anything else (unlikely
	// for signal 0) is treated conservatively as "alive" — see the PidProbe
	// doc comment: a false "alive" can only move a verdict toward caution.
	if err == syscall.ESRCH {
		return false
	}
	return true
}
