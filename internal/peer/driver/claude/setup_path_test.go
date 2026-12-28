package claude

import (
	"bytes"
	"context"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type pathRunner struct {
	fakeRunner
	name string
}

func (r *pathRunner) Run(c context.Context, n string, a []string, d string, e []string, b *bytes.Buffer, cb func(int)) ([]byte, error) {
	r.name = n
	return r.fakeRunner.Run(c, n, a, d, e, b, cb)
}
func TestInvokeUsesSetupExecutable(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "fake-claude")
	bare := filepath.Join(root, "bare-claude")
	if err := os.WriteFile(exe, []byte("\x7fELFnative Claude fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bare, []byte("\x7fELFbare Claude fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	get := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return root
		}
		return ""
	}
	path, _ := seatpaths.ConfigPath(get, nil)
	if err := seatpaths.Write(path, map[string]string{"claude": exe}); err != nil {
		t.Fatal(err)
	}
	r := &pathRunner{fakeRunner: fakeRunner{
		stdout: []byte(fmt.Sprintf(okEnvelopeFmt, "s", "claude-opus-4-5-20260101", "s", "claude-opus-4-5-20260101", "s")),
		seatResolver: func(command string) string {
			if command == exe {
				return exe
			}
			return bare
		},
	}}
	d := New(Config{Runner: r, Getenv: get, BlobRoot: filepath.Join(root, "blobs")})
	_, err := d.Invoke(context.Background(), testEngagement(), "offline")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(r.name) != filepath.Base(exe) || !strings.HasPrefix(filepath.Base(filepath.Dir(r.name)), "peer-seat-frozen-") {
		t.Fatalf("driver ran %q, want the verified copy of saved setup executable %q", r.name, exe)
	}
}
