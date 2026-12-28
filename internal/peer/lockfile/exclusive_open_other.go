//go:build !windows

package lockfile

func RetryExclusiveOpen(error) bool { return false }

func RetryLockObservation(error) bool { return false }
