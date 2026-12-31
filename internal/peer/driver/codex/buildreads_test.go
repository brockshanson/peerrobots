package codex

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func TestAHireOpensWhatPeerListedAndKeepsHiddenFilesClosed(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lib, secret := filepath.Join(root, "lib"), filepath.Join(root, "lib", "keys")
	work := filepath.Join(root, "work")
	for _, dir := range []string{secret, work} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	signIn := filepath.Join(lib, "pip.conf")
	if err := os.WriteFile(signIn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"darwin", "linux", "windows"} {
		env := map[string]string{"HOME": root, "USERPROFILE": root, "ProgramData": filepath.Join(root, "shared")}
		d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), WorkspaceWrite: true, CodexHome: filepath.Join(root, "codex"),
			Hidden: func() (hidden.Files, error) { return hidden.Files{Paths: []string{secret}}, nil }, Getenv: func(k string) string { return env[k] }})
		d.platform = platform
		if !d.LimitJobReads() {
			t.Fatalf("%s: a hire cannot be limited", platform)
		}
		for _, also := range [][]string{nil, {lib}} {
			_, args, err := d.sandboxArgs("workspace-write", jobReads{dir: work, also: also, closed: []string{signIn}})
			if err != nil {
				t.Fatal(err)
			}
			text := strings.Join(args, " ")
			if got := strings.Contains(text, strconv.Quote(lib)+`="read"`); got != (also != nil) {
				t.Errorf("%s: with %q the folder is open=%v in %s", platform, also, got, text)
			}
			for _, closed := range []string{secret, signIn} {
				if !strings.Contains(text, strconv.Quote(closed)+`="deny"`) {
					t.Errorf("%s: %s is not closed in %s", platform, closed, text)
				}
			}
		}
	}
}

func TestPeersSandboxForCodexClosesWhatPeerFound(t *testing.T) {
	root := t.TempDir()
	signIn := filepath.Join(root, "pip.conf")
	if err := os.WriteFile(signIn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	signIn, err := filepath.EvalSymlinks(signIn)
	if err != nil {
		t.Fatal(err)
	}
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), WorkspaceWrite: true, Getenv: func(string) string { return "" }})
	d.platform = "darwin"
	paths, _, err := (&splitRun{d: d}).commandFence(launchPlan{write: true, job: jobReads{closed: []string{signIn}}}, root, "/x", "/y", "/z", root)
	if err != nil || !slices.Contains(paths.Hidden, signIn) {
		t.Errorf("closed %q, %v", paths.Hidden, err)
	}
}

func TestWhatCommandsPrintedIsPassedOn(t *testing.T) {
	stdout := []byte(`{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"one"}}
not json
{"type":"item.completed","item":{"type":"agent_message","text":"no","aggregated_output":"no"}}
{"type":"item.completed","item":{"type":"command_execution","aggregated_output":""}}
{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"two"}}
`)
	var got []string
	tellOutput(&driver.Engagement{}, stdout)
	tellOutput(&driver.Engagement{CommandOutput: func(text string) { got = append(got, text) }}, stdout)
	if !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("got %q", got)
	}
}
