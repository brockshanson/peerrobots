package hidden

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTemporaryHomesAreHiddenBeforeOneExists(t *testing.T) {
	tmp := realTemp(t)
	t.Setenv("TMPDIR", tmp)
	_, getenv := world(t, "", nil)
	privateHomes = PrivateHomes
	files, err := Load(getenv, "linux")
	if err != nil {
		t.Fatal(err)
	}
	homes, err := PrivateHomes()
	if err != nil || filepath.Dir(homes) != tmp || !slices.Contains(files.Paths, homes) {
		t.Fatalf("%q, %v; hidden %q", homes, err, files.Paths)
	}
	own, other := filepath.Join(homes, "own"), filepath.Join(homes, "other", ".gemini", "antigravity-cli", "antigravity-oauth-token")
	write(t, filepath.Join(own, "f"), "")
	write(t, other, "made-up")
	if got := files.Around(own).Paths; slices.Contains(got, homes) || !slices.Contains(got, other) {
		t.Errorf("around its own home: %q", got)
	}
}

func TestAFolderThatOthersCanOpenIsRefused(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	homes, err := PrivateHomes()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(homes, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := PrivateHomes(); err == nil {
		t.Error("a folder that others can open was used")
	}
	if err := os.Remove(homes); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), homes); err != nil {
		t.Fatal(err)
	}
	if _, err := PrivateHomes(); err == nil {
		t.Error("a link was used")
	}
}
