//go:build linux

package gemini

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLinuxSocketMasksFindsOnlyDistinctUnixSockets(t *testing.T) {
	previous, prevSession := linuxSocketCandidates, linuxSessionCandidates
	t.Cleanup(func() { linuxSocketCandidates, linuxSessionCandidates = previous, prevSession })
	linuxSessionCandidates = func() []string { return nil }
	t.Chdir(t.TempDir())

	const socket = "docker.sock"
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Symlink(socket, "docker-link.sock"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("not-a-socket", []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(socket)
	if err != nil {
		t.Fatal(err)
	}

	linuxSocketCandidates = []string{socket, "docker-link.sock", "not-a-socket", "absent.sock", socket}
	if got := linuxSocketMasks(); !slices.Equal(got, []string{real}) {
		t.Fatalf("linuxSocketMasks() = %q, want only resolved socket %q; symlinks must resolve, non-sockets and absences must be skipped, and duplicates must collapse", got, real)
	}
}
