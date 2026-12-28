//go:build !windows

package setup

func restrictReceiptToOwner(string) error { return nil }
