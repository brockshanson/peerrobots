//go:build linux

package claude

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
)

func TestSeatStartsBehindTheProcessWall(t *testing.T) {
	if procwall.Check() != nil {
		t.Skip("this host has no wall")
	}
	script := "cat /proc/$PPID/environ 2>/dev/null | wc -c"
	var out bytes.Buffer
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := startProcess(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	got := out.Bytes()
	if strings.TrimSpace(string(got)) != "0" {
		t.Fatalf("the seat read %s bytes of peer's own environment", strings.TrimSpace(string(got)))
	}
}
