package gemini

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func rootBinary(t *testing.T, rootOnly bool) agyBinary {
	t.Helper()
	old := onlyRootCanReplace
	onlyRootCanReplace = func(string) bool { return rootOnly }
	t.Cleanup(func() { onlyRootCanReplace = old })
	path := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := bindAgyPath(path, agySourceSetup)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAgyThatOnlyRootCanReplaceRunsInPlace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows resolves another launcher")
	}
	b := rootBinary(t, true)
	frozen, err := freezeAgyBinary(b)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := agyfreeze.SHA256File(b.Path)
	if frozen.binary.Path != b.Path || frozen.pin.SHA != want {
		t.Fatalf("runs %s with fingerprint %q, want %s with %q", frozen.binary.Path, frozen.pin.SHA, b.Path, want)
	}
	if err := frozen.verify(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.Path, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if frozen.verify() == nil {
		t.Fatal("a changed agy passed its check")
	}
	if err := frozen.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.Path); err != nil {
		t.Fatalf("closing the run removed the installed agy: %v", err)
	}

	b = rootBinary(t, true)
	b.wantSHA = "0000"
	var refusal *driver.SeatBinaryError
	if _, err := freezeAgyBinary(b); !errors.As(err, &refusal) || refusal.Reason != driver.SeatBinaryStoredChanged {
		t.Fatalf("an agy that differs from the stored one gave %v", err)
	}
}

func TestAgyThatAUserCanReplaceIsCopied(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows resolves another launcher")
	}
	b := rootBinary(t, false)
	frozen, err := freezeAgyBinary(b)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = frozen.close() }()
	if frozen.binary.Path == b.Path {
		t.Fatal("peer ran a file that the user can change")
	}
}
