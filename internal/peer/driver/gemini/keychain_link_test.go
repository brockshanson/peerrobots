package gemini

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func withTmpdirPlatform(t *testing.T, goos string) {
	t.Helper()
	prev := tmpdirPlatform
	tmpdirPlatform = goos
	t.Cleanup(func() { tmpdirPlatform = prev })
}

func TestScopedHomeLinksTheDarwinLoginKeychain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS Keychains has no native-Windows directory-link equivalent")
	}
	withTmpdirPlatform(t, "darwin")
	realHome := t.TempDir()
	keychains := filepath.Join(realHome, keychainsRelDir)
	if err := os.MkdirAll(keychains, 0o700); err != nil {
		t.Fatal(err)
	}
	sh, err := newScopedHome(fenceReadOnly, realHome, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	got, err := os.Readlink(filepath.Join(sh.Root, keychainsRelDir))
	if err != nil || got != keychains || !sh.KeychainLinked {
		t.Fatalf("scoped HOME has no link to the login keychain: %q %v linked=%v", got, err, sh.KeychainLinked)
	}
	sh.Close()
	if _, err := os.Lstat(keychains); err != nil {
		t.Fatalf("closing the scoped HOME touched the real keychains: %v", err)
	}
}

func TestScopedHomeLinksNoKeychainOffDarwinOrWhenAbsent(t *testing.T) {
	for _, c := range []struct {
		goos   string
		create bool
	}{{"linux", true}, {"darwin", false}} {
		withTmpdirPlatform(t, c.goos)
		realHome := t.TempDir()
		if c.create {
			if err := os.MkdirAll(filepath.Join(realHome, keychainsRelDir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		sh, err := newScopedHome(fenceReadOnly, realHome, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(sh.Root, keychainsRelDir)); !os.IsNotExist(err) || sh.KeychainLinked {
			t.Fatalf("%s create=%v: unexpected keychain link (%v)", c.goos, c.create, err)
		}
		sh.Close()
	}
}
