//go:build windows

package supervisor

import "syscall"

const (
	processQueryLimitedInformation = 0x1000
	// STILL_ACTIVE (259): GetExitCodeProcess's sentinel for "has not
	// exited". This is the one failure this port knowingly collapses: a
	// process that genuinely exited WITH code 259 is indistinguishable
	// from a live one and reads back as alive — a documented Windows wart
	// ("don't exit with 259"), tolerated here because a false "alive" can
	// only move the evaluator's verdict toward caution (suspect, never
	// abandoned), exactly like unix pid-reuse.
	stillActive = 259

	errorInvalidParameter = syscall.Errno(87)
)

// DefaultPidProbe is the windows port of the unix probe (probe_unix.go —
// read its doc comment for why liveness must come from the kernel, not
// os.Process, and for the caution bias behind both ports).
func DefaultPidProbe(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		// ERROR_INVALID_PARAMETER: no process with this pid — genuinely
		// dead. Access denied (or anything else): a process exists that
		// we cannot query, or an unexpected failure — both read as
		// "alive" so the verdict can only move toward caution.
		return err != errorInvalidParameter
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}
