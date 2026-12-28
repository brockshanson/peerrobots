//go:build !windows

package setup

import (
	"os"
	"testing"
)

func assertReceiptOwnerOnly(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("receipt mode = %o, want 600", perm)
	}
}
