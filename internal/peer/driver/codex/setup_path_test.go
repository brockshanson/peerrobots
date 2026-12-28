package codex

import (
	"bytes"
	"context"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type pathRunner struct {
	fakeRunner
	name string
}

func (r *pathRunner) Run(c context.Context, n string, a []string, d string, e []string, b *bytes.Buffer, p *provstream.Tap, cb func(int)) ([]byte, error) {
	r.name = n
	return r.fakeRunner.Run(c, n, a, d, e, b, p, cb)
}
func TestInvokeUsesSetupExecutable(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "fake-codex")
	bare := filepath.Join(root, "bare-codex")
	if err := os.WriteFile(exe, []byte("\x7fELFnative Codex fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bare, []byte("\x7fELFbare Codex fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	get := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return root
		}
		return ""
	}
	path, _ := seatpaths.ConfigPath(get, nil)
	if err := seatpaths.Write(path, map[string]string{"codex": exe}); err != nil {
		t.Fatal(err)
	}
	r := &pathRunner{fakeRunner: fakeRunner{seatResolver: func(command string) string {
		if command == exe {
			return exe
		}
		return bare
	}}}
	d := New(Config{Runner: r, Getenv: get, BlobRoot: filepath.Join(root, "blobs")})
	_, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "setup-path", Turn: 1}, "offline")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(r.name) != filepath.Base(exe) || !strings.HasPrefix(filepath.Base(filepath.Dir(r.name)), "peer-seat-frozen-") {
		t.Fatalf("driver ran %q, want the verified copy of saved setup executable %q", r.name, exe)
	}
}

func TestVersionProbeUsesSetupExecutable(t *testing.T) {
	root := t.TempDir()
	exe := fakecli.Install(t, root, "fake-codex", fakecli.Config{Stdout: "codex-cli 7.8.9\n"})
	get := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return root
		}
		return ""
	}
	path, _ := seatpaths.ConfigPath(get, nil)
	if err := seatpaths.Write(path, map[string]string{"codex": exe}); err != nil {
		t.Fatal(err)
	}
	if got := detectCodexVersionWith(get); got != "7.8.9" {
		t.Fatalf("version probe ignored setup executable: %q", got)
	}
}
