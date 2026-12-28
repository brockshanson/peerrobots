//go:build !darwin && !linux && !windows

package askbudget

import (
	"context"
	"os"
)

func tryLock(f *os.File) (bool, error) { return false, fail("budget_io_error") }
func unlock(f *os.File)                {}
func replaceState(_ context.Context, dir *os.File, root, temp string) error {
	return fail("budget_io_error")
}
func syncDirectory(dir *os.File) error { return fail("budget_io_error") }

func readFlags() int { return os.O_RDONLY }
