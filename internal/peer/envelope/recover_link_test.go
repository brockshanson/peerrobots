package envelope

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRecoverAssignedArtifactRefusesALink(t *testing.T) {
	workdir, outside := t.TempDir(), filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(outside, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := os.Symlink
	if runtime.GOOS == "windows" {
		link = os.Link
	}
	if err := link(outside, filepath.Join(workdir, "eng_x.result")); err != nil {
		t.Fatal(err)
	}
	if stored, err := RecoverAssignedArtifact(t.TempDir(), ArtifactRecovery{EngagementID: "eng_x", Turn: 1, Workdir: workdir, BlobRoot: t.TempDir()}); err == nil || stored {
		t.Fatalf("recovered through a link: %v, %v", stored, err)
	}
}
