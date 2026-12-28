//go:build darwin

package agyfreeze

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Freeze sets the BSD user-immutable flag (uchg) on path via chflags(2).
// With uchg set, rename-over, truncate-write, and unlink all fail with
// EPERM even when the containing directory remains fully writable by the
// same user — uchg is enforced at the vnode level ahead of
// directory-permission checks. chmod a-w is NOT a substitute: it does not
// stop rename-over, which is the write shape agy's self-updater is observed
// to use (a `.old` backup plus an atomic replace).
//
// Freeze can be cleared by the file's owner or root without a securelevel
// change (unlike schg, the system-immutable flag) — this stops an ordinary
// unprivileged self-updater, the actual observed threat model, not a
// deliberately privileged one.
func Freeze(path string) error {
	if err := unix.Chflags(path, unix.UF_IMMUTABLE); err != nil {
		return fmt.Errorf("chflags uchg %s: %w", path, err)
	}
	return nil
}

// Unfreeze clears the uchg flag set by Freeze. Freeze also blocks the
// harness's own cleanup of the file (rename/unlink included), so Unfreeze
// must run before any attempt to remove or replace a frozen path.
func Unfreeze(path string) error {
	if err := unix.Chflags(path, 0); err != nil {
		return fmt.Errorf("chflags nouchg %s: %w", path, err)
	}
	return nil
}

func freezeTreePath(path string, _ bool) error { return Freeze(path) }

func unfreezeTreePath(path string, _ bool) error { return Unfreeze(path) }
