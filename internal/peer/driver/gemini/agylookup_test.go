package gemini

import (
	"os"
	"path/filepath"
	"testing"
)

// isolateAgyLookup gives an agy-resolution test a private setup profile and
// an empty PATH. Without it, seatpaths.Saved can prefer the operator's agy
// from ~/.config/peerrobots/seat-paths.json over the fake being tested.
func isolateAgyLookup(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	configHome := filepath.Join(root, "config")
	home := filepath.Join(root, "home")
	for _, dir := range []string{configHome, home} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("make private agy lookup directory: %v", err)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv(agyBinEnv, "")
}
