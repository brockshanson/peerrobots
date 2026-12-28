//go:build !failpoint

package failpoint

import (
	"os"
	"testing"
)

func TestDefaultBuildIgnoresEnvironment(t *testing.T) {
	t.Setenv("PEER_FAILPOINT", RegistryUpdateAfterLock+":exit")
	Hit(RegistryUpdateAfterLock)
	if got := os.Getenv("PEER_FAILPOINT"); got == "" {
		t.Fatal("test did not install its positive-control environment value")
	}
}
