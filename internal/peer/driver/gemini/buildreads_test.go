package gemini

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestOnlyAHireKeepsItsReadsToItsWorktree(t *testing.T) {
	for _, tc := range []struct {
		name                string
		ask, write, ownWall bool
		want                bool
	}{
		{"a hire", false, true, true, true},
		{"a hire without peer's fence", false, true, false, runtime.GOOS != "darwin"},
		{"an ask", true, true, true, false},
		{"a read-only run", false, false, true, false},
	} {
		d := New(Config{Ask: tc.ask, WorkspaceWrite: tc.write})
		d.jobFence = tc.ownWall
		if got := d.KeepsJobReads(); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestASignInThatPeerFoundIsHiddenForTheTurn(t *testing.T) {
	stubPlatform(t, "darwin")
	stubUserTempDirs(t, "/var/folders/ab/cd/T")
	home, ws := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "Library", "Keychains"), 0o700); err != nil {
		t.Fatal(err)
	}
	signIn := filepath.Join(home, "pip.conf")
	if err := os.WriteFile(signIn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := New(Config{WorkspaceWrite: true, RealHome: home, VersionProbe: func() string { return agyVersionMeasured }})
	sh, err := d.prepareFence(ws, signIn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sh.Close)
	if !slices.ContainsFunc(sh.hidden, func(p string) bool { return strings.HasSuffix(p, "/pip.conf") }) {
		t.Errorf("hidden %q", sh.hidden)
	}
}

func TestAHiresOpenedFoldersReachPeersFence(t *testing.T) {
	work := t.TempDir()
	if out, err := exec.Command("git", "-C", work, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	d := New(Config{WorkspaceWrite: true, Getenv: func(string) string { return "" }})
	d.jobFence = true
	o, err := d.open(&driver.Engagement{ReadAlso: []string{"/opt/lib"}}, work)
	if err != nil || !slices.Equal(o.also, []string{"/opt/lib"}) {
		t.Errorf("got %q, %v", o.also, err)
	}
}
