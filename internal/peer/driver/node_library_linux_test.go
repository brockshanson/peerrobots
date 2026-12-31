package driver

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/elftest"
)

func TestCopilotRefusesANodeWhoseCopyLosesItsLibrary(t *testing.T) {
	entry := filepath.Join(t.TempDir(), "npm-loader.js")
	if err := os.WriteFile(entry, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := PinCopilotExecutable(entry, elftest.Needing(t, "libpeer-absent.so.1", "$ORIGIN/../lib"), nil)
	var refusal *SeatBinaryError
	if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryNodeLibrary || !strings.Contains(err.Error(), "libpeer-absent.so.1") {
		t.Fatalf("pin error = %v, want the missing library named", err)
	}
	for name, node := range map[string]string{
		"its library is in a system folder": elftest.Needing(t, "libc.so.6", "$ORIGIN/../lib"),
		"it names no folder of its own":     elftest.Needing(t, "libpeer-absent.so.1", "/opt/lib"),
	} {
		pinned, err := PinCopilotExecutable(entry, node, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := pinned.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNPMCopilotIsSavedWithoutANodeThatNeedsItsFolder(t *testing.T) {
	dir := resolvedFixturePath(t, t.TempDir())
	loader := writeStoreFixture(t, filepath.Join(dir, "node_modules", "@github", "copilot", "npm-loader.js"), "#!/usr/bin/env node\n")
	writeStoreFixture(t, filepath.Join(filepath.Dir(loader), "package.json"), `{"name":"@github/copilot"}`)
	copilot := writeStoreFixture(t, filepath.Join(dir, "node_modules", "@github", "copilot-linux-x64", "copilot"), nativeBody)
	node := elftest.Needing(t, "libpeer-node.so.1", "/opt/lib:$ORIGIN/lib")
	if NodeNeedsItsFolder(node) {
		t.Error("a library that is not beside Node counts as beside it")
	}
	writeStoreFixture(t, filepath.Join(filepath.Dir(node), "lib", "libpeer-node.so.1"), "library")
	if !NodeNeedsItsFolder(node) {
		t.Error("the library beside Node was not seen")
	}
	if NodeNeedsItsFolder("no-such-node") {
		t.Error("a missing Node needs a folder")
	}
	if src, err := StoreSource("copilot", loader, node); err != nil || src.File != copilot || src.Node != "" {
		t.Errorf("%+v, %v; want only %s", src, err, copilot)
	}
}
