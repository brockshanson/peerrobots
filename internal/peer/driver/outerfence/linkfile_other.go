//go:build !windows

package outerfence

// RestrictPrivateCopyToOwner is a no-op where mode 0600 already limits the copy.
func RestrictPrivateCopyToOwner(string) error { return nil }
