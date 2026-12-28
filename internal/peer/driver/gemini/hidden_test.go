package gemini

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func TestScopedHomeHidesTheFiles(t *testing.T) {
	requireGeminiSymlink(t, "missing", filepath.Join(t.TempDir(), "link"))
	stubPlatform(t, "darwin")
	stubUserTempDirs(t, "/var/folders/ab/cd/T")
	realHome, ws := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(realHome, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, write := range []bool{false, true} {
		source := hidden.Source(func() (hidden.Files, error) { return hidden.Files{Paths: []string{"/h/.ssh"}}, nil })
		d := New(Config{WorkspaceWrite: write, RealHome: realHome, Hidden: source, VersionProbe: func() string { return agyVersionMeasured }})
		sh, err := d.prepareFence(ws)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sh.Close)
		cfg := filepath.Join(sh.Root, settingsRelPath)
		blob, err := os.ReadFile(cfg)
		if err != nil || !strings.Contains(string(blob), "read_file(/h/.ssh)") || !strings.Contains(string(blob), "write_file(/private/tmp)") {
			t.Fatalf("write=%v: %v\n%s", write, err, blob)
		}
		args := fenceRelevantArgs(d.fenceMode(), ws, sh.AgentID)
		if v := verifyFence(args, d.fenceMode(), sh, ws); !v.Verified {
			t.Fatalf("write=%v: %s", write, v.Reason)
		}
		if err := os.WriteFile(cfg, []byte(strings.Replace(string(blob), "/h/.ssh", "/h/other", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if v := verifyFence(args, d.fenceMode(), sh, ws); v.Verified {
			t.Errorf("write=%v: accepted settings that no longer hide the file", write)
		}
	}
	d := New(Config{RealHome: realHome, Hidden: func() (hidden.Files, error) { return hidden.Files{}, errors.New("bad policy") }})
	if _, err := d.prepareFence(ws); err == nil {
		t.Error("prepared a launch without a list")
	}
}

func TestAStarInAHiddenNameStopsGeminiOnLinux(t *testing.T) {
	stubPlatform(t, "linux")
	d := New(Config{RealHome: t.TempDir(), Hidden: func() (hidden.Files, error) { return hidden.Files{Paths: []string{"/h/a*b"}}, nil }})
	if _, err := d.prepareFence(t.TempDir()); err == nil || !strings.Contains(err.Error(), "a*b") {
		t.Errorf("err %v", err)
	}
}
