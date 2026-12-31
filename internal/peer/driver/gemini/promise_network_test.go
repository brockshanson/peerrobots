//go:build linux

package gemini

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

const connectScript = `#!/bin/sh
echo STARTED
read -r _
exec python3 -Ic 'import socket,sys
s=socket.socket(socket.AF_UNIX); s.settimeout(3)
try:
    s.connect(sys.argv[1]); print("REACHED", s.recv(20))
except OSError as e: print("REFUSED", e)' "$1"
`

func answering(t *testing.T, path string) net.Listener {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("DOCKER"))
			_ = c.Close()
		}
	}()
	return l
}

func startHire(t *testing.T, dir, sock string) string {
	t.Helper()
	lane := filepath.Join(dir, "lane")
	stand := filepath.Join(dir, "agy")
	for _, err := range []error{os.MkdirAll(lane, 0o700), os.WriteFile(filepath.Join(lane, ".git"), []byte("gitdir: /nowhere\n"), 0o600), os.WriteFile(stand, []byte(connectScript), 0o700)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	spawn, err := buildLinuxSpawnWithWSLInfo(fenceWorkspaceWrite, lane, stand, []string{sock}, wsl.Info{})
	if err != nil {
		t.Fatal(err)
	}
	if v := verifyLinuxWrapper(spawn); !v.Verified {
		t.Fatalf("%+v", v)
	}
	cmd := exec.Command(spawn.Path, spawn.Args...)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	n, _ := out.Read(buf)
	if !strings.Contains(string(buf[:n]), "STARTED") {
		t.Fatalf("did not start: %q", buf[:n])
	}
	_, _ = in.Write([]byte("\n"))
	n, _ = out.Read(buf)
	_ = cmd.Wait()
	return string(buf[:n])
}

func shortDir(t *testing.T) string {
	dir, err := os.MkdirTemp("/var/tmp", "ps")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestPromisePodmanAndRootlessDockerSocketsAreMasked(t *testing.T) {
	old := linuxSessionCandidates
	t.Cleanup(func() { linuxSessionCandidates = old })
	linuxSessionCandidates = outerfence.SessionBusCandidates
	for _, name := range []string{"podman/podman.sock", "docker.sock", "bus", "there"} {
		t.Run(name, func(t *testing.T) {
			dir := shortDir(t)
			t.Setenv("XDG_RUNTIME_DIR", dir)
			sock := filepath.Join(dir, name)
			if name == "there" {
				t.Setenv("DOCKER_HOST", "unix://"+sock)
			}
			if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
				t.Fatal(err)
			}
			l := answering(t, sock)
			defer l.Close()
			if got := startHire(t, dir, sock); !strings.Contains(got, "REFUSED") {
				t.Errorf("the hire's wrapper leaves %s open: %s", name, got)
			}
		})
	}
}
